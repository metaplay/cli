/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/hashicorp/go-version"
	"github.com/rs/zerolog/log"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
)

// sdkFilesEnvVar names a directory of SDK files to use for a project on the SDK's NuGet packages,
// in place of those of its SDK release on the portal, such as the MetaplaySDK directory of an SDK
// build that is not on the portal.
const sdkFilesEnvVar = "METAPLAYCLI_SDK_FILES"

// The Dockerfile of a project on the SDK's NuGet packages, in the SDK release's files.
const sdkPackagesDockerfile = "Dockerfile.server-packages"

// The version of the contract with sdkPackagesDockerfile that this CLI builds images by: what it
// passes to the build and expects of the images. An SDK release names its version with
// packageImageContract in version.yaml.
const packageImageContract = 1

// The files of an SDK release's MetaplaySDK directory that a project on the SDK's NuGet packages
// builds its server images and deploys its web clients with. A path ending in '/' is a directory.
var sdkReleaseFiles = []string{
	"version.yaml",
	sdkPackagesDockerfile,
	"Dockerfile.server.dockerignore",
	"entrypoint/output/",
	"ToyBox/output/",
	"WebClientPresets/",
}

// sdkFilesDir returns the directory of the SDK's files that server image builds and web client
// deployments use: the project's MetaplaySDK directory, or for a project on the SDK's NuGet
// packages, the files of the SDK release of the packages at its sdkVersion, which are downloaded
// from the portal and cached.
func sdkFilesDir(ctx context.Context, project *metaproj.MetaplayProject) (string, error) {
	if !project.UsesSdkPackages() {
		return project.GetSdkRootDir(), nil
	}

	packagesVersion := project.Config.SdkVersion
	sdkVersion := metaproj.SdkReleaseOfPackages(packagesVersion)
	dir := strings.TrimSpace(os.Getenv(sdkFilesEnvVar))
	isOverride := dir != ""
	if isOverride {
		log.Info().Msgf("Using the SDK files in %s (%s)", styles.RenderTechnical(dir), sdkFilesEnvVar)
	} else {
		var err error
		dir, err = sdkReleaseFilesDir(ctx, sdkVersion)
		if err != nil {
			return "", err
		}
	}

	// The files must be of the project's SDK version, or the image would build the packages of one
	// release with the Dockerfile and binaries of another.
	metadata, err := metaproj.LoadSdkVersionMetadata(dir)
	if err != nil {
		return "", clierrors.Wrapf(err, "Failed to read the SDK files in %s", dir)
	}
	if !metadata.SdkVersion.Equal(sdkVersion) {
		err := clierrors.Newf("The SDK files in %s are of SDK %s, but the project's packages (sdkVersion %s) are of SDK %s", dir, metadata.SdkVersion, packagesVersion, sdkVersion)
		if isOverride {
			return "", err.WithSuggestion(fmt.Sprintf("Point %s at the files of SDK %s", sdkFilesEnvVar, sdkVersion))
		}
		return "", err.WithSuggestion(fmt.Sprintf("Remove %s to download the files again", dir))
	}
	return dir, nil
}

// sdkReleaseFilesDir returns the directory of the release files of an SDK version in the user's
// cache, downloading the SDK from the portal first if they are not there. The user must be logged
// in and able to get the SDK from the portal even when its files are cached. The cache drops the
// files of other SDK versions after a day without use.
func sdkReleaseFilesDir(ctx context.Context, sdkVersion *version.Version) (string, error) {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", clierrors.Wrap(err, "Failed to find the user's cache directory")
	}
	filesRoot := filepath.Join(cacheDir, "metaplay", "sdk-files")
	dir := filepath.Join(filesRoot, sdkVersion.String())

	authProvider, err := auth.NewDefaultAuthProvider()
	if err != nil {
		return "", err
	}
	tokenSet, err := tui.RequireLoggedIn(ctx, authProvider)
	if err != nil {
		return "", err
	}
	portalClient := portalapi.NewClient(tokenSet)
	if err := ensureSdkDownloadContractsAccepted(ctx, portalClient, false); err != nil {
		return "", err
	}
	versionInfo, err := portalClient.FindSdkVersionByVersionOrName(sdkVersion.String())
	if err != nil {
		return "", clierrors.Wrapf(err, "Failed to find SDK %s on the portal", sdkVersion)
	}
	if versionInfo == nil {
		return "", clierrors.Newf("SDK %s is not on the portal", sdkVersion).
			WithSuggestion("Check sdkVersion in metaplay-project.yaml, and the available versions with 'metaplay get sdk-versions'")
	}
	if _, err := os.Stat(filepath.Join(dir, "version.yaml")); err == nil {
		log.Debug().Msgf("Using the cached files of SDK %s in %s", sdkVersion, dir)
		pruneSdkFilesCache(filesRoot, dir, time.Now())
		return dir, nil
	}

	log.Info().Msgf("Downloading the files of SDK %s from the Metaplay portal", styles.RenderTechnical(sdkVersion.String()))
	zipPath, err := portalClient.DownloadSdkByVersionID(os.TempDir(), versionInfo.ID, nil)
	if err != nil {
		return "", clierrors.Wrapf(err, "Failed to download SDK %s", sdkVersion)
	}
	defer func() { _ = os.Remove(zipPath) }()

	// Extract into a directory of its own and move it in place, so that an interrupted download
	// leaves no partial files where a later build would take them.
	if err := os.MkdirAll(filesRoot, 0o755); err != nil {
		return "", clierrors.Wrapf(err, "Failed to create %s", filesRoot)
	}
	tmpDir, err := os.MkdirTemp(filesRoot, ".download-")
	if err != nil {
		return "", clierrors.Wrapf(err, "Failed to create a directory in %s", filesRoot)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	if err := extractSdkReleaseFiles(zipPath, tmpDir); err != nil {
		return "", clierrors.Wrapf(err, "Failed to extract the files of SDK %s", sdkVersion)
	}
	if err := os.Rename(tmpDir, dir); err != nil {
		// Another build may have put them in place meanwhile.
		if _, statErr := os.Stat(filepath.Join(dir, "version.yaml")); statErr != nil {
			return "", clierrors.Wrapf(err, "Failed to move the files of SDK %s to %s", sdkVersion, dir)
		}
	}
	pruneSdkFilesCache(filesRoot, dir, time.Now())
	return dir, nil
}

// The SDK files cache drops the files of an SDK version, and an interrupted download, that no build
// has used for this long.
const sdkFilesCacheMaxAge = 24 * time.Hour

// pruneSdkFilesCache marks the files in keep, in the SDK files cache in filesRoot, as used now, by
// their modification time, and removes the other entries of the cache that no build has used for
// sdkFilesCacheMaxAge.
func pruneSdkFilesCache(filesRoot, keep string, now time.Time) {
	if err := os.Chtimes(keep, now, now); err != nil {
		log.Debug().Msgf("Failed to mark %s as used in the SDK files cache: %v", keep, err)
	}
	entries, err := os.ReadDir(filesRoot)
	if err != nil {
		log.Debug().Msgf("Failed to list the SDK files cache %s: %v", filesRoot, err)
		return
	}
	for _, entry := range entries {
		path := filepath.Join(filesRoot, entry.Name())
		if path == keep {
			continue
		}
		info, err := entry.Info()
		if err != nil || now.Sub(info.ModTime()) < sdkFilesCacheMaxAge {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			log.Debug().Msgf("Failed to remove %s from the SDK files cache: %v", path, err)
		}
	}
}

// checkPackageImageContract checks that this CLI knows the image build contract of the SDK release
// files in dir.
func checkPackageImageContract(dir string) error {
	metadata, err := metaproj.LoadSdkVersionMetadata(dir)
	if err != nil {
		return clierrors.Wrapf(err, "Failed to read the SDK files in %s", dir)
	}
	switch {
	case metadata.PackageImageContract == packageImageContract:
		return nil
	case metadata.PackageImageContract == 0:
		return clierrors.Newf("The SDK files in %s have no packageImageContract in version.yaml, so they cannot build the server image of a project on the SDK's NuGet packages", dir)
	case metadata.PackageImageContract > packageImageContract:
		return clierrors.Newf("SDK %s builds server images by version %d of the image build contract, which this CLI does not know (it knows version %d)", metadata.SdkVersion, metadata.PackageImageContract, packageImageContract).
			WithSuggestion("Update the Metaplay CLI")
	default:
		return clierrors.Newf("SDK %s builds server images by version %d of the image build contract, which this CLI no longer supports (it supports version %d)", metadata.SdkVersion, metadata.PackageImageContract, packageImageContract).
			WithSuggestion("Update the project's Metaplay SDK with 'metaplay update sdk'")
	}
}

// The release files that are extracted under another name. The package build ignores the same files
// as Dockerfile.server, by BuildKit's ignore file of the Dockerfile it builds with.
var sdkReleaseFileTargets = map[string]string{
	"Dockerfile.server.dockerignore": sdkPackagesDockerfile + ".dockerignore",
}

// extractSdkReleaseFiles extracts the sdkReleaseFiles of an SDK release archive's MetaplaySDK
// directory into targetDir.
func extractSdkReleaseFiles(zipPath, targetDir string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("failed to open the SDK archive: %w", err)
	}
	defer func() { _ = reader.Close() }()

	for _, file := range reader.File {
		name, ok := strings.CutPrefix(file.Name, "MetaplaySDK/")
		if !ok || file.FileInfo().IsDir() || !isSdkReleaseFile(name) {
			continue
		}
		if !fs.ValidPath(name) {
			return fmt.Errorf("invalid path in the SDK archive: %s", file.Name)
		}
		target := name
		if renamed, ok := sdkReleaseFileTargets[name]; ok {
			target = renamed
		}
		if err := extractZipFile(file, filepath.Join(targetDir, filepath.FromSlash(target))); err != nil {
			return err
		}
	}
	if _, err := os.Stat(filepath.Join(targetDir, sdkPackagesDockerfile)); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the SDK archive has no MetaplaySDK/%s: the SDK release predates the SDK's NuGet packages", sdkPackagesDockerfile)
	}
	return nil
}

func isSdkReleaseFile(name string) bool {
	for _, p := range sdkReleaseFiles {
		if name == p || (strings.HasSuffix(p, "/") && strings.HasPrefix(name, p)) {
			return true
		}
	}
	return false
}

// extractZipFile writes a file of a zip archive to targetPath, with its permissions, so that the
// entrypoint and ToyBox binaries stay executable.
func extractZipFile(file *zip.File, targetPath string) error {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return fmt.Errorf("failed to create the directory of %s: %w", targetPath, err)
	}
	src, err := file.Open()
	if err != nil {
		return fmt.Errorf("failed to open %s in the SDK archive: %w", path.Base(file.Name), err)
	}
	defer func() { _ = src.Close() }()
	mode := file.Mode().Perm() | 0o600
	dst, err := os.OpenFile(targetPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("failed to create %s: %w", targetPath, err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return fmt.Errorf("failed to write %s: %w", targetPath, err)
	}
	return dst.Close()
}
