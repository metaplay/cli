/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/hashicorp/go-version"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
)

// Checks if Node.js is installed and verifies the version
func checkNodeVersion(ctx context.Context, recommendedVersion *version.Version) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	// Run the 'node --version' command
	cmd := exec.CommandContext(ctx, "node", "--version")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out

	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return clierrors.New("Node.js is not installed or not in PATH").
			WithSuggestion("Install Node.js from https://nodejs.org/")
	}

	// Node.js version output starts with 'v' (e.g., "v22.13.1"), so strip it
	installedVersionStr := strings.TrimSpace(out.String())
	installedVersionStr = strings.TrimPrefix(installedVersionStr, "v")

	// Parse installed Node version
	installedVersion, err := version.NewVersion(installedVersionStr)
	if err != nil {
		return fmt.Errorf("failed to parse Node.js version from '%s': %w", installedVersionStr, err)
	}

	// Fail if version older than recommended.
	if installedVersion.LessThan(recommendedVersion) {
		return clierrors.Newf("Node.js version %s or higher is required, but found %s", recommendedVersion, installedVersionStr).
			WithSuggestion("Upgrade Node.js (e.g. via your version manager such as nvm, fnm, or volta)")
	}

	// Print the info.
	badge := styles.RenderMuted(fmt.Sprintf("[minimum: %s]", recommendedVersion))
	installedMajorVersion := installedVersion.Segments()[0]
	installedMinorVersion := installedVersion.Segments()[1]
	requiredMajorVersion := recommendedVersion.Segments()[0]
	requiredMinorVersion := recommendedVersion.Segments()[1]
	if installedMajorVersion > requiredMajorVersion {
		badge = badge + " " + styles.RenderWarning(fmt.Sprintf("[warning: major version is more recent than expected v%s; downgrade if you encounter any problems]", recommendedVersion))
	} else if installedMinorVersion > requiredMinorVersion {
		badge = badge + " " + styles.RenderWarning("[warning: minor version is more recent; downgrade if you encounter any problems]")
	}

	log.Info().Msgf("%s Node.js detected: %s %s", styles.RenderSuccess("✓"), styles.RenderTechnical(installedVersion.String()), badge)

	return nil
}

// Checks if pnpm is installed and verifies the version
func checkPnpmVersion(ctx context.Context, recommendedVersion *version.Version) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	// Run the 'pnpm --version' command
	cmd := exec.CommandContext(ctx, "pnpm", "--version")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return clierrors.New("pnpm is not installed or not in PATH").
			WithSuggestion("Install pnpm from https://pnpm.io/installation")
	}

	// Parse pnpm version
	installedVersionStr := strings.TrimSpace(stdout.String())
	installedVersion, err := version.NewVersion(installedVersionStr)
	if err != nil {
		return fmt.Errorf("failed to parse pnpm version from '%s': %w", installedVersionStr, err)
	}

	// Fail if installed version is older than required.
	if installedVersion.LessThan(recommendedVersion) {
		return clierrors.Newf("pnpm version %s or higher is required, but found %s", recommendedVersion, installedVersion).
			WithSuggestion("Upgrade pnpm (e.g. 'pnpm self-update', or via corepack)")
	}

	// Grab versions.
	installedMajorVersion := installedVersion.Segments()[0]
	installedMinorVersion := installedVersion.Segments()[1]
	requiredMajorVersion := recommendedVersion.Segments()[0]
	requiredMinorVersion := recommendedVersion.Segments()[1]

	// If installed major version is more recent than expected, fail.
	if installedMajorVersion > requiredMajorVersion {
		return fmt.Errorf("detected pnpm version %s is too recent; expecting v%s", installedVersion, recommendedVersion)
	}

	// Print the info.
	badge := styles.RenderMuted(fmt.Sprintf("[minimum: %s]", recommendedVersion))
	if installedMinorVersion > requiredMinorVersion {
		badge = badge + " " + styles.RenderWarning("[warning: minor version is more recent; downgrade if you encounter any problems]")
	}

	log.Info().Msgf("%s pnpm detected:    %s %s", styles.RenderSuccess("✓"), styles.RenderTechnical(installedVersion.String()), badge)

	return nil
}

func checkDashboardToolVersions(ctx context.Context, project *metaproj.MetaplayProject) error {
	sdkMetadata, err := project.SdkMetadata()
	if err != nil {
		return err
	}

	// Check for Node installation and minimum required version.
	if err := checkNodeVersion(ctx, sdkMetadata.RecommendedNodeVersion); err != nil {
		return err
	}

	// Check for pnpm installation and minimum required version.
	if err := checkPnpmVersion(ctx, sdkMetadata.RecommendedPnpmVersion); err != nil {
		return err
	}

	log.Info().Msg("")

	return nil
}

// Cleans dashboard build artifacts: node_modules from the project root, MetaplaySDK/Frontend and the project dashboard folder, and the dist folders under the latter two.
// The rest of the project is not searched for dist folders, as those can hold files that are not build output.
// The paths are the project's own ones: absolute or relative to the working directory, with the SDK and dashboard paths joined to the project root path if they are relative.
func cleanTemporaryDashboardFiles(projectRootPath string, sdkPath string, dashboardPath string) error {
	log.Info().Msg("Cleaning up dashboard build artifacts...")
	// Collect all folders to delete
	var foldersToDelete []string

	// project root node_modules
	foldersToDelete = append(foldersToDelete, filepath.Join(projectRootPath, "node_modules"))

	// sdk frontend node_modules
	if err := filepath.WalkDir(filepath.Join(sdkPath, "Frontend"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "node_modules" {
			foldersToDelete = append(foldersToDelete, path)
			// Skip walking into this directory
			return filepath.SkipDir
		}
		return nil
	}); err != nil {
		return fmt.Errorf("failed to collect node_modules folders in MetaplaySDK/Frontend/: %w", err)
	}

	// dashboard node_modules
	foldersToDelete = append(foldersToDelete, filepath.Join(dashboardPath, "node_modules"))

	// dist folders of the sdk frontend and the dashboard
	for _, root := range []string{filepath.Join(sdkPath, "Frontend"), dashboardPath} {
		if link := findLinkOnPath(projectRootPath, root); link != "" {
			log.Warn().Msgf("Not removing dist folders in %s, as %s is a link", root, link)
		} else if mayContainFolder(root, projectRootPath) || mayContainFolder(root, sdkPath) {
			log.Warn().Msgf("Only removing the top-level dist of %s, as the project or the SDK is inside it", root)
			foldersToDelete = append(foldersToDelete, filepath.Join(root, "dist"))
		} else {
			foldersToDelete = append(foldersToDelete, findDistFolders(root)...)
		}
	}

	// Delete the collected folders
	deletedCount := 0
	for _, folder := range foldersToDelete {
		if _, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		log.Info().Msgf("Deleting folder: %s", folder)
		// note: If the folder is a symbolic link, RemoveAll removes the link without deleting the contents.
		if err := os.RemoveAll(folder); err != nil {
			log.Warn().Msgf("Failed to delete folder %s: %s", folder, err)
		} else {
			deletedCount++
		}
	}

	log.Info().Msgf("Deleted %d folders", deletedCount)

	return nil
}

// Returns whether parent is folder or one of the folders above it, or that cannot be determined. If folder is a
// link, that covers both the folders above the link and those above its target.
func mayContainFolder(parent string, folder string) bool {
	// By path, for the folders above a link.
	absoluteParent, err := filepath.Abs(parent)
	if err != nil {
		return true
	}
	absoluteFolder, err := filepath.Abs(folder)
	if err != nil {
		return true
	}
	if relative, err := filepath.Rel(absoluteParent, absoluteFolder); err == nil && filepath.IsLocal(relative) {
		return true
	}

	// On disk, for the folders above the target. The working directory can be a link too.
	parentInfo, err := os.Stat(parent)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	info, err := os.Stat(folder)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	for !os.SameFile(info, parentInfo) {
		// Not filepath.Join or filepath.Dir: they remove the '..', which leads elsewhere if folder is a link.
		folder += string(filepath.Separator) + ".."
		above, err := os.Stat(folder)
		if err != nil {
			return true
		}
		if os.SameFile(above, info) {
			return false // The root of the file system.
		}
		info = above
	}
	return true
}

// Returns whether the entry is a symbolic link or a Windows junction, which is reported as irregular.
func isLink(mode fs.FileMode) bool {
	return mode&(fs.ModeSymlink|fs.ModeIrregular) != 0
}

// Returns the first link on the way from base to folder, or an empty string. Links in or above base do not count.
// Both must be absolute or relative to the working directory.
func findLinkOnPath(base string, folder string) string {
	path, parts := filepath.Clean(folder), []string{"."}
	if relative, err := filepath.Rel(base, folder); err == nil {
		path, parts = filepath.Clean(base), strings.Split(relative, string(filepath.Separator))
	}
	for _, part := range parts {
		path = filepath.Join(path, part)
		if part == ".." || path == filepath.Clean(base) {
			continue
		}
		if info, err := os.Lstat(path); err == nil && isLink(info.Mode()) {
			return path
		}
	}
	return ""
}

// Finds the dist folders under root, including links with that name. Links are not followed, and node_modules,
// .git and the plugin that the SDK ships as a built file are not searched. Folders mounted under root are searched
// like any other. Folders that cannot be read are skipped with a warning.
func findDistFolders(root string) []string {
	var folders []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				log.Warn().Msgf("Failed to search for dist folders: %s", err)
			}
			return nil
		}
		switch name := d.Name(); {
		case name == "node_modules" || name == ".git" || name == "MetaplayImxLinkSdkJsPlugin":
		case name == "dist" && path != root && (d.IsDir() || isLink(d.Type())):
			folders = append(folders, path)
		default:
			return nil
		}
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
	return folders
}
