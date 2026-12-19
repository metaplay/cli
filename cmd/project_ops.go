/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"archive/zip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/filesetwriter"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/rs/zerolog/log"
	"github.com/tidwall/sjson"
)

// Check if the specified path is a valid directory.
func isDirectory(path string) bool {
	fileInfo, err := os.Stat(path)
	if err != nil {
		return false
	}
	return fileInfo.IsDir()
}

// Directories that never hold a Unity project of the game: build output, caches and dependencies.
var unityProjectSearchSkipDirs = map[string]bool{"Library": true, "Temp": true, "Logs": true, "obj": true, "bin": true, "node_modules": true}

// Find a Unity project within the specified root path. Returns the path relative to rootPath.
// Hidden directories (starting with a dot) are skipped.
func findUnityProjectPath(rootPath string) (string, error) {
	found, err := findUnityProjectPaths(rootPath, 1, nil)
	if err != nil {
		return "", err
	}
	if len(found) == 0 {
		return "", fmt.Errorf("unable to find Unity project directory within %d levels of %s", unityProjectSearchMaxDepth, rootPath)
	}
	return found[0], nil
}

// unityProjectSearchMaxDepth is how many directory levels below the root a Unity project is looked for. It keeps
// the search fast in a large repository.
const unityProjectSearchMaxDepth = 5

// findUnityProjectPaths finds the Unity projects within rootPath, at most limit of them (0 for all), in walk
// order. Returns paths relative to rootPath. Hidden directories, build output and the directories below rootPath
// that skipDir (when given) accepts are skipped, and so is everything inside a Unity project and everything more
// than unityProjectSearchMaxDepth levels below rootPath.
func findUnityProjectPaths(rootPath string, limit int, skipDir func(path string) bool) ([]string, error) {
	var found []string
	err := filepath.WalkDir(rootPath, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			// A directory that cannot be read holds no project the command could write to anyway.
			if path != rootPath && entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		if path != rootPath && (strings.HasPrefix(entry.Name(), ".") || unityProjectSearchSkipDirs[entry.Name()]) {
			return filepath.SkipDir
		}
		if path != rootPath && skipDir != nil && skipDir(path) {
			return filepath.SkipDir
		}

		relPath, err := filepath.Rel(rootPath, path)
		if err != nil {
			return fmt.Errorf("failed to resolve path to %s (from %s): %w", path, rootPath, err)
		}
		// Unity projects do not nest, so nothing inside one needs walking.
		if validateUnityProjectPath(rootPath, relPath) == nil {
			found = append(found, relPath)
			if limit > 0 && len(found) >= limit {
				return filepath.SkipAll
			}
			return filepath.SkipDir
		}
		if relPath != "." && strings.Count(relPath, string(filepath.Separator))+1 >= unityProjectSearchMaxDepth {
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to scan sub-directory: %w", err)
	}
	return found, nil
}

// Check that the provided Unity project directory is valid (relative to the project root).
func validateUnityProjectPath(rootPath string, unityProjectPath string) error {
	// Validate Unity project path
	if filepath.IsAbs(unityProjectPath) {
		return fmt.Errorf("unity-project path must be a relative path: %s", unityProjectPath)
	}
	if strings.Contains(unityProjectPath, "..") {
		return fmt.Errorf("unity-project path must not contain '..': %s", unityProjectPath)
	}

	// Validate that the path exists and is a directory
	unityProjectPathAbs := filepath.Join(rootPath, unityProjectPath)
	info, err := os.Stat(unityProjectPathAbs)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("unity project path does not exist: %s", unityProjectPathAbs)
		}
		return fmt.Errorf("error accessing unity project path: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("unity project path must be a directory: %s", unityProjectPathAbs)
	}

	// Validate that it looks like a Unity project (has required directories and files)
	requiredPaths := map[string]string{
		"Assets":                 "Assets directory",
		"ProjectSettings":        "ProjectSettings directory",
		"Packages":               "Packages directory",
		"Packages/manifest.json": "Unity project manifest",
	}

	for pathSuffix, description := range requiredPaths {
		path := filepath.Join(unityProjectPathAbs, pathSuffix)
		if _, err := os.Stat(path); err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("%s does not appear to be a Unity project (no %s found): %s", unityProjectPathAbs, description, path)
			}
			return fmt.Errorf("error accessing Unity project's %s: %w", description, err)
		}
	}

	return nil
}

// applyReplacements replaces placeholder tokens of the form {{{KEY}}} in the input string
// using the provided replacements map. It logs discovered placeholders and whether a
// replacement was provided. Returns the updated string and an error if unreplaced placeholders remain.
// Example: input "Assets/{{{UNITY_PROJECT_DIR}}}/Foo" with map{"UNITY_PROJECT_DIR": "UnityClient"}
// becomes "Assets/UnityClient/Foo".
func applyReplacements(input string, replacements map[string]string) (string, error) {
	// Detect all triple-braced placeholders in the input and print them.
	// Pattern matches {{{SOME_TOKEN}}}, capturing the token name in group 1.
	re := regexp.MustCompile(`\{\{\{([^}]+)\}\}\}`)
	matches := re.FindAllStringSubmatch(input, -1)
	if len(matches) > 0 {
		log.Debug().Msgf("Found %d template placeholder(s):", len(matches))
		seen := map[string]bool{}
		for _, m := range matches {
			if len(m) < 2 {
				continue
			}
			key := m[1]
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = true
			if val, ok := replacements[key]; ok {
				log.Debug().Msgf("  {{{%s}}} -> %q", key, val)
			} else {
				return "", fmt.Errorf("no replacement provided for placeholder {{{%s}}}", key)
			}
		}
	}

	// Perform token substitution. We intentionally do not attempt to normalize
	// separators here since the input may be used for both Windows and
	// Unity-style (forward slash) paths.
	out := input
	for k, v := range replacements {
		token := "{{{" + k + "}}}"
		out = strings.ReplaceAll(out, token, v)
	}

	// Return an error listing the unreplaced placeholders
	remaining := re.FindAllString(out, -1)
	if len(remaining) > 0 {
		return out, fmt.Errorf("unreplaced placeholders remain: %v", remaining)
	}

	return out, nil
}

// downloadSdkWithProgress downloads the SDK zip to a temp file with a progress bar.
// Returns the path to the downloaded zip file. The caller must remove it when done.
func downloadSdkWithProgress(tokenSet *auth.TokenSet, sdkVersionInfo *portalapi.SdkVersionInfo) (string, error) {
	tmpDir := os.TempDir()
	portalClient := portalapi.NewClient(tokenSet)

	label := fmt.Sprintf("Downloading Metaplay SDK v%s", sdkVersionInfo.Version)
	var sdkZipPath string

	err := tui.RunWithProgressBar(label, func(update func(current, total int64)) error {
		var dlErr error
		sdkZipPath, dlErr = portalClient.DownloadSdkByVersionID(tmpDir, sdkVersionInfo.ID, update)
		return dlErr
	})
	if err != nil {
		return "", fmt.Errorf("failed to download SDK version '%s': %w", sdkVersionInfo.Version, err)
	}

	log.Debug().Msgf("Downloaded SDK version '%s' (ID: %s)", sdkVersionInfo.Version, sdkVersionInfo.ID)
	return sdkZipPath, nil
}

// Download the SDK version specified by versionInfo and extract it to the
// targetProjectPath. Directories listed in excludedDirs are not extracted.
func downloadAndExtractSdk(tokenSet *auth.TokenSet, targetProjectPath string, versionInfo *portalapi.SdkVersionInfo, excludedDirs []string) error {
	// Download the SDK archive to temp directory.
	tmpDir := os.TempDir()
	portalClient := portalapi.NewClient(tokenSet)

	var sdkZipPath string
	var err error

	// Download the specific version
	sdkZipPath, err = portalClient.DownloadSdkByVersionID(tmpDir, versionInfo.ID, nil)
	if err != nil {
		return fmt.Errorf("failed to download SDK version '%s': %w", versionInfo.Version, err)
	}
	log.Debug().Msgf("Downloaded SDK version '%s' (ID: %s)", versionInfo.Version, versionInfo.ID)
	defer func() { _ = os.Remove(sdkZipPath) }()

	// Validate the SDK archive file.
	sdkMetadata, err := validateSdkZipFile(sdkZipPath)
	if err != nil {
		return fmt.Errorf("invalid Metaplay SDK archive: %w", err)
	}
	log.Debug().Msgf("Use downloaded SDK archive: %s (v%s)", sdkZipPath, sdkMetadata.SdkVersion)

	// Extract SDK into target directory.
	if err := extractSdkFromZip(targetProjectPath, sdkZipPath, excludedDirs); err != nil {
		return fmt.Errorf("failed to extract SDK archive: %w", err)
	}

	return nil
}

func resolveSdkSource(targetProjectPath, sdkSource string) (string, *metaproj.MetaplayVersionMetadata, error) {
	// Sdk source can be either an existing directory or a path to the MetaplaySDK zip file
	if sdkSource != "" && isDirectory(sdkSource) {
		// Refer (don't copy) to the specified MetaplaySDK directory.
		relativePathToSdk, err := filepath.Rel(targetProjectPath, sdkSource)
		if err != nil {
			return "", nil, fmt.Errorf("failed to construct relative path to MetaplaySDK: %w", err)
		}

		// Ensure the SDK directory is valid.
		sdkMetadata, err := validateSdkDirectory(sdkSource)
		if err != nil {
			return "", nil, err
		}

		return relativePathToSdk, sdkMetadata, nil
	} else {
		// Validate the SDK archive file.
		sdkMetadata, err := validateSdkZipFile(sdkSource)
		if err != nil {
			return "", nil, fmt.Errorf("invalid Metaplay SDK archive: %w", err)
		}
		log.Debug().Msgf("Use local SDK archive file: %s (v%s)", sdkSource, sdkMetadata.SdkVersion)

		// Extract SDK into target directory.
		if err := extractSdkFromZip(targetProjectPath, sdkSource, nil); err != nil {
			return "", nil, fmt.Errorf("failed to extract SDK archive: %w", err)
		}

		return "MetaplaySDK", sdkMetadata, nil
	}
}

// Check that the target directory is a valid MetaplaySDK/ distribution.
// Note: Only works with R32 and above (requires version.yaml).
func validateSdkDirectory(sdkDirPath string) (*metaproj.MetaplayVersionMetadata, error) {
	log.Debug().Msgf("Validate Metaplay SDK directory: %s", sdkDirPath)
	versionMetadata, err := metaproj.LoadSdkVersionMetadata(sdkDirPath)
	if err != nil {
		return nil, err
	}

	return versionMetadata, err
}

func validateSdkZipFile(sdkZipPath string) (*metaproj.MetaplayVersionMetadata, error) {
	// Check if file exists
	fileInfo, err := os.Stat(sdkZipPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("SDK archive file does not exist: %s", sdkZipPath)
		}
		return nil, fmt.Errorf("error accessing SDK archive file: %w", err)
	}

	// Check if it's a regular file (not a directory)
	if !fileInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("SDK archive path is not a regular file: %s", sdkZipPath)
	}

	// Check file extension
	if !strings.HasSuffix(strings.ToLower(sdkZipPath), ".zip") {
		return nil, fmt.Errorf("SDK archive must have .zip extension: %s", sdkZipPath)
	}

	// Open and validate ZIP archive
	reader, err := zip.OpenReader(sdkZipPath)
	if err != nil {
		return nil, fmt.Errorf("invalid ZIP archive: %w", err)
	}
	defer func() { _ = reader.Close() }()

	// Find and read version.yaml from the ZIP
	var versionFile *zip.File
	for _, f := range reader.File {
		if f.Name == "MetaplaySDK/version.yaml" {
			versionFile = f
			break
		}
	}
	if versionFile == nil {
		return nil, fmt.Errorf("MetaplaySDK/version.yaml not found in ZIP archive")
	}

	// Open and read the version.yaml file
	rc, err := versionFile.Open()
	if err != nil {
		return nil, fmt.Errorf("failed to open version.yaml in ZIP: %w", err)
	}
	defer func() { _ = rc.Close() }()

	content, err := io.ReadAll(rc)
	if err != nil {
		return nil, fmt.Errorf("failed to read version.yaml from ZIP: %w", err)
	}

	// Parse the version metadata
	versionMetadata, err := metaproj.ParseVersionMetadata(content)
	if err != nil {
		return nil, err
	}

	return versionMetadata, nil
}

// Extract only the MetaplaySDK/ directory from the release zip into the target
// project directory. Directories listed in excludedDirs are skipped.
func extractSdkFromZip(targetDir string, sdkZipPath string, excludedDirs []string) error {
	// Open the zip archive
	reader, err := zip.OpenReader(sdkZipPath)
	if err != nil {
		return fmt.Errorf("failed to open ZIP archive: %w", err)
	}
	defer func() { _ = reader.Close() }()

	log.Debug().Msgf("Extracting SDK to: %s", targetDir)

	// \todo enable check later -- just override files for now: refuse to extract if
	// MetaplaySDK/ already exists in the target directory.
	// metaplaySdkPath := filepath.Join(targetDir, "MetaplaySDK")
	// if _, err := os.Stat(metaplaySdkPath); err == nil {
	// 	return fmt.Errorf("MetaplaySDK directory already exists in target: %s", metaplaySdkPath)
	// }

	// Extract only files from MetaplaySDK directory
	for _, file := range reader.File {
		// Only process files that are within the MetaplaySDK directory
		if !strings.HasPrefix(file.Name, "MetaplaySDK/") {
			continue
		}

		// Skip excluded directories
		if isSdkPathInDirs(file.Name, excludedDirs) {
			continue
		}

		// Construct target path
		targetPath := filepath.Join(targetDir, file.Name)

		if file.FileInfo().IsDir() {
			// Create directory
			if err := os.MkdirAll(targetPath, 0755); err != nil {
				return fmt.Errorf("failed to create directory %s: %w", targetPath, err)
			}
			continue
		}

		// Create parent directories if they don't exist
		if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
			return fmt.Errorf("failed to create parent directory for %s: %w", targetPath, err)
		}

		// Create the file
		outFile, err := os.Create(targetPath)
		if err != nil {
			return fmt.Errorf("failed to create file %s: %w", targetPath, err)
		}

		// Open the zip file
		rc, err := file.Open()
		if err != nil {
			_ = outFile.Close()
			return fmt.Errorf("failed to open zip file %s: %w", file.Name, err)
		}

		// Copy the contents
		_, err = io.Copy(outFile, rc)
		_ = rc.Close()
		_ = outFile.Close()
		if err != nil {
			return fmt.Errorf("failed to write file %s: %w", targetPath, err)
		}
	}

	return nil
}

// installerTemplateFile is a single file entry within an installer template.
// Text files have a non-empty Text field and binary files have a non-empty Bytes field.
type installerTemplateFile struct {
	Path  string
	Text  string
	Bytes string
}

// installerTemplateProject is the parsed form of a project/dashboard template JSON.
type installerTemplateProject struct {
	Version int
	Files   []installerTemplateFile
}

// processTemplateFiles adds all template files to the plan with appropriate replacements
// and conflict policies. This is the shared logic used by both collectFromTemplate and
// collectFromTemplateInZip.
func processTemplateFiles(plan *filesetwriter.Plan, template installerTemplateProject, dstRoot string, replacements map[string]string, skipSample bool) error {
	for _, file := range template.Files {
		// Skip MetaplayHelloWorld files if requested
		if skipSample && strings.Contains(file.Path, "MetaplayHelloWorld") {
			log.Debug().Msgf("Skipping sample file: %s", file.Path)
			continue
		}

		// Resolve destination path (fill in templates)
		fileDstPath, err := applyReplacements(filepath.Join(dstRoot, file.Path), replacements)
		if err != nil {
			return fmt.Errorf("failed to apply replacements to file path %s: %w", file.Path, err)
		}

		// Unity .meta files are skipped on conflict to preserve existing GUIDs
		isMetaFile := strings.HasSuffix(file.Path, ".meta")

		// Resolve file content: with template replacements for text files, base64-decoding for binary files
		if file.Text != "" {
			content, err := applyReplacements(file.Text, replacements)
			if err != nil {
				return fmt.Errorf("failed to apply replacements to file content %s: %w", file.Path, err)
			}
			if isMetaFile {
				plan.AddSkipExisting(fileDstPath, []byte(content), 0644)
			} else {
				plan.Add(fileDstPath, []byte(content), 0644)
			}
		} else if file.Bytes != "" {
			bytes, err := base64.StdEncoding.DecodeString(file.Bytes)
			if err != nil {
				return fmt.Errorf("failed to decode base64 string for file %s: %w", fileDstPath, err)
			}
			if isMetaFile {
				plan.AddSkipExisting(fileDstPath, bytes, 0644)
			} else {
				plan.Add(fileDstPath, bytes, 0644)
			}
		}
	}

	return nil
}

// buildTemplateReplacements constructs the replacement map from a project config and
// extra replacements. Used by both collectFromTemplate and collectFromTemplateInZip.
func buildTemplateReplacements(config *metaproj.ProjectConfig, extraReplacements map[string]string) map[string]string {
	unityProjectDir := config.UnityProjectDir //nolint:staticcheck // Project init is the remaining legitimate use.
	if unityProjectDir == "." {
		unityProjectDir = ""
	} else if unityProjectDir != "" && !strings.HasSuffix(unityProjectDir, "/") {
		unityProjectDir = unityProjectDir + "/"
	}

	templateReplacements := map[string]string{
		"RELATIVE_PATH_TO_SDK": config.SdkRootDir,
		"UNITY_PROJECT_DIR":    unityProjectDir,
		"PROJECT_HUMAN_ID":     config.ProjectHumanID,
		"PROJECT_NAME":         config.ProjectHumanID, // Removed in R34
	}
	maps.Copy(templateReplacements, extraReplacements)

	// Log template replacements.
	log.Debug().Msgf("Template replacements:")
	for k, v := range templateReplacements {
		log.Debug().Msgf("  %s: %s", k, v)
	}

	return templateReplacements
}

// collectFromTemplate reads the installer template from the SDK on disk and adds all
// resolved files to the given plan without writing anything to disk.
// dstPath - Root directory for installed files, relative to metaplay project dir.
// skipSample - If true, skip files in MetaplayHelloWorld directory.
func collectFromTemplate(plan *filesetwriter.Plan, project *metaproj.MetaplayProject, dstPath string, templateFileName string, extraReplacements map[string]string, skipSample bool) error {
	// Resolve path to installer template file
	templatePath := filepath.Join(project.GetSdkRootDir(), "Installer", templateFileName)
	if _, err := os.Stat(templatePath); err != nil {
		return fmt.Errorf("unable to find template file at %s: %w", templatePath, err)
	}

	// Read the template file
	templateJSON, err := os.ReadFile(templatePath)
	if err != nil {
		return fmt.Errorf("failed to read template file: %w", err)
	}

	// Parse the template
	var template installerTemplateProject
	if err := json.Unmarshal(templateJSON, &template); err != nil {
		return fmt.Errorf("failed to parse template file: %w", err)
	}

	if template.Version != 1 {
		return fmt.Errorf("unsupported installer project template version %d", template.Version)
	}
	if len(template.Files) == 0 {
		return fmt.Errorf("installer project template does not have any files")
	}

	dstRoot := filepath.Join(project.RelativeDir, dstPath)
	replacements := buildTemplateReplacements(&project.Config, extraReplacements)

	return processTemplateFiles(plan, template, dstRoot, replacements, skipSample)
}

// collectFromTemplateInZip reads the installer template from inside a zip archive
// and adds all resolved files to the plan. Used when the SDK has not been extracted
// to disk yet (the template is read directly from the zip).
func collectFromTemplateInZip(plan *filesetwriter.Plan, zipPath string, templateFileName string, dstRoot string, config *metaproj.ProjectConfig, extraReplacements map[string]string, skipSample bool) error {
	// Open the zip archive.
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("failed to open zip archive: %w", err)
	}
	defer func() { _ = reader.Close() }()

	// Find the template file inside the zip.
	entryName := "MetaplaySDK/Installer/" + templateFileName
	var templateFile *zip.File
	for _, f := range reader.File {
		if f.Name == entryName {
			templateFile = f
			break
		}
	}
	if templateFile == nil {
		return fmt.Errorf("template file %s not found in zip archive", entryName)
	}

	// Read the template JSON from the zip.
	rc, err := templateFile.Open()
	if err != nil {
		return fmt.Errorf("failed to open template file in zip: %w", err)
	}
	defer func() { _ = rc.Close() }()

	templateJSON, err := io.ReadAll(rc)
	if err != nil {
		return fmt.Errorf("failed to read template file from zip: %w", err)
	}

	// Parse the template.
	var template installerTemplateProject
	if err := json.Unmarshal(templateJSON, &template); err != nil {
		return fmt.Errorf("failed to parse template file: %w", err)
	}

	if template.Version != 1 {
		return fmt.Errorf("unsupported installer project template version %d", template.Version)
	}
	if len(template.Files) == 0 {
		return fmt.Errorf("installer project template does not have any files")
	}

	replacements := buildTemplateReplacements(config, extraReplacements)

	return processTemplateFiles(plan, template, dstRoot, replacements, skipSample)
}

// computeManifestUpdate reads the Unity project's Packages/manifest.json, adds
// the MetaplaySDK/Client reference, and returns the updated content without writing.
func computeManifestUpdate(project *metaproj.MetaplayProject) (string, []byte, error) {
	const packageName = "io.metaplay.unitysdk"

	manifestPath := filepath.Join(project.GetUnityProjectDir(), "Packages", "manifest.json")

	// Convert the SDK directory to a relative path from manifest.json.
	relativePath, err := filepath.Rel(filepath.Dir(manifestPath), project.GetSdkRootDir())
	if err != nil {
		return "", nil, fmt.Errorf("failed to compute relative path: %w", err)
	}
	log.Debug().Msgf("Relative path to MetaplaySDK (from Unity Packages/ directory): %s", relativePath)

	// Read the Unity project's Packages/manifest.json file
	manifestData, err := os.ReadFile(manifestPath)
	if err != nil {
		return "", nil, fmt.Errorf("failed to read manifest.json: %w", err)
	}

	// Prepare the client reference
	clientDir := filepath.ToSlash(filepath.Join(relativePath, "Client"))
	clientRef := fmt.Sprintf("file:%s", clientDir)

	// Add or update the package reference using sjson
	escapedPackageName := strings.ReplaceAll(packageName, ".", "\\.")
	updatedManifest, err := sjson.SetBytes(manifestData, fmt.Sprintf("dependencies.%s", escapedPackageName), clientRef)
	if err != nil {
		return "", nil, fmt.Errorf("failed to update manifest.json: %w", err)
	}

	log.Debug().Msgf("Successfully computed manifest.json update: \"%s\" from \"%s\"", packageName, clientRef)
	return manifestPath, updatedManifest, nil
}
