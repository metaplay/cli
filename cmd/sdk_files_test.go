/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/go-version"
	"github.com/metaplay/cli/pkg/metaproj"
)

const testVersionYaml = `sdkVersion: %s
defaultDotnetRuntimeVersion: "11.0"
defaultServerChartVersion: 0.12.0
defaultBotClientChartVersion: 0.4.2
minInfraVersion: 0.2.9
minServerChartVersion: 0.10.0
minBotClientChartVersion: 0.4.2
minDotnetSdkVersion: 11.0.0
nodeVersion: 26.13.0
pnpmVersion: 12.29.0
`

func writeTestSdkZip(t *testing.T, files map[string]os.FileMode) string {
	t.Helper()
	zipPath := filepath.Join(t.TempDir(), "sdk.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for name, mode := range files {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(mode)
		entry, err := w.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte("content of " + name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return zipPath
}

// The archive's MetaplaySDK directory is extracted, without the archive's other files, and the
// binaries stay executable.
func TestExtractSdkReleaseFiles(t *testing.T) {
	zipPath := writeTestSdkZip(t, map[string]os.FileMode{
		"MetaplaySDK/version.yaml":                     0o644,
		"MetaplaySDK/Dockerfile.server-packages":       0o644,
		"MetaplaySDK/entrypoint/output/entrypoint":     0o755,
		"MetaplaySDK/ToyBox/output/toybox":             0o755,
		"MetaplaySDK/WebClientPresets/blazor.yaml":     0o644,
		"MetaplaySDK/Dockerfile.server":                0o644,
		"MetaplaySDK/Dockerfile.server.dockerignore":   0o644,
		"MetaplaySDK/PrebuiltDashboard/index.html":     0o644,
		"MetaplaySDK/Backend/Cloud/Cloud.csproj":       0o644,
		"MetaplaySDK/entrypoint/main.go":               0o644,
		"MetaplaySDK/Dockerfile.server-packages.extra": 0o644,
		"README.md": 0o644,
		"Samples/HelloWorld/metaplay-project.yaml":   0o644,
		"MetaplaySDK/WebClientPresetsOther/foo.yaml": 0o644,
	})
	targetDir := t.TempDir()
	if err := extractSdkReleaseFiles(zipPath, targetDir); err != nil {
		t.Fatal(err)
	}

	var got []string
	err := filepath.WalkDir(targetDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(targetDir, path)
		got = append(got, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	want := []string{
		"Backend/Cloud/Cloud.csproj",
		"Dockerfile.server",
		"Dockerfile.server-packages",
		"Dockerfile.server-packages.extra",
		"Dockerfile.server.dockerignore",
		"PrebuiltDashboard/index.html",
		"ToyBox/output/toybox",
		"WebClientPresets/blazor.yaml",
		"WebClientPresetsOther/foo.yaml",
		"entrypoint/main.go",
		"entrypoint/output/entrypoint",
		"version.yaml",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("extracted files:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Windows has no Unix permissions.
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(filepath.Join(targetDir, "entrypoint", "output", "entrypoint"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Errorf("entrypoint mode = %v, want it executable", info.Mode().Perm())
	}
}

// An SDK release from before the SDK's NuGet packages has no Dockerfile for them.
func TestExtractSdkReleaseFiles_NoDockerfile(t *testing.T) {
	zipPath := writeTestSdkZip(t, map[string]os.FileMode{"MetaplaySDK/version.yaml": 0o644, "MetaplaySDK/Dockerfile.server": 0o644})
	if err := extractSdkReleaseFiles(zipPath, t.TempDir()); err == nil || !strings.Contains(err.Error(), "no MetaplaySDK/Dockerfile.server-packages") {
		t.Errorf("extractSdkReleaseFiles() = %v, want the error about the missing Dockerfile.server-packages", err)
	}
}

// An archive entry that would land outside the target directory is refused. Backslashes separate a
// path's elements only on Windows.
func TestExtractSdkReleaseFiles_PathOutside(t *testing.T) {
	names := []string{"MetaplaySDK/../outside"}
	if runtime.GOOS == "windows" {
		names = append(names, `MetaplaySDK/a\..\..\outside`)
	}
	for _, name := range names {
		zipPath := writeTestSdkZip(t, map[string]os.FileMode{name: 0o644, "MetaplaySDK/Dockerfile.server-packages": 0o644})
		if err := extractSdkReleaseFiles(zipPath, filepath.Join(t.TempDir(), "files")); err == nil || !strings.Contains(err.Error(), "invalid path") {
			t.Errorf("extractSdkReleaseFiles() with %s = %v, want the error about an invalid path", name, err)
		}
	}
}

// The files of METAPLAYCLI_SDK_FILES are used when they are of the release of the project's packages.
func TestSdkFilesDir_Override(t *testing.T) {
	testCases := []struct {
		name            string
		packagesVersion string
		filesVersion    string
		wantErr         string
	}{
		{name: "same version", packagesVersion: "40.0.0", filesVersion: "40.0.0"},
		{name: "second publish", packagesVersion: "40.0.0.2", filesVersion: "40.0.0"},
		{name: "second publish of a pre-release", packagesVersion: "40.0.0.1-rc.1", filesVersion: "40.0.0-rc.1"},
		{name: "patch release", packagesVersion: "40.0.1", filesVersion: "40.0.0", wantErr: "are of SDK 40.0.0"},
		{name: "other version", packagesVersion: "40.0.0", filesVersion: "41.0.0", wantErr: "are of SDK 41.0.0, but the project's packages (sdkVersion 40.0.0) are of SDK 40.0.0"},
		{name: "other pre-release", packagesVersion: "40.0.0.1-rc.2", filesVersion: "40.0.0-rc.1", wantErr: "are of SDK 40.0.0-rc.1"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			filesDir := t.TempDir()
			content := strings.Replace(testVersionYaml, "%s", tc.filesVersion, 1)
			if err := os.WriteFile(filepath.Join(filesDir, "version.yaml"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv(sdkFilesEnvVar, filesDir)
			project, err := metaproj.NewMetaplayProject(".", &metaproj.ProjectConfig{SdkVersion: version.Must(version.NewVersion(tc.packagesVersion))})
			if err != nil {
				t.Fatal(err)
			}

			dir, err := sdkFilesDir(context.Background(), project)
			if tc.wantErr == "" {
				if err != nil || dir != filesDir {
					t.Errorf("sdkFilesDir() = %q, %v, want %q", dir, err, filesDir)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("sdkFilesDir() = %q, %v, want an error containing %q", dir, err, tc.wantErr)
			}
		})
	}
}

// The SDK files cache keeps the files of the SDK version in use, and drops the other entries that
// no build has used for a day.
func TestPruneSdkFilesCache(t *testing.T) {
	filesRoot := t.TempDir()
	now := time.Now()
	old := now.Add(-2 * sdkFilesCacheMaxAge)
	for name, modTime := range map[string]time.Time{
		"40.0.0":          old,
		"40.0.0-pre1":     now.Add(-sdkFilesCacheMaxAge / 2),
		"39.0.0":          old,
		".download-fresh": now,
		".download-stale": old,
	} {
		dir := filepath.Join(filesRoot, name)
		if err := os.MkdirAll(filepath.Join(dir, "entrypoint"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dir, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}

	keep := filepath.Join(filesRoot, "40.0.0")
	pruneSdkFilesCache(filesRoot, keep, now)

	entries, err := os.ReadDir(filesRoot)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	if want := []string{".download-fresh", "40.0.0", "40.0.0-pre1"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("left in the cache: %v, want %v", got, want)
	}
	info, err := os.Stat(keep)
	if err != nil {
		t.Fatal(err)
	}
	if now.Sub(info.ModTime()) > time.Minute {
		t.Errorf("the files in use were last used at %v, want now", info.ModTime())
	}
}

// A CLI builds only the SDK versions it knows, since what it passes to the SDK's Dockerfile depends
// on the version.
func TestSdkFilesDir_NewerThanSupported(t *testing.T) {
	t.Setenv(sdkFilesEnvVar, "")
	for _, packagesVersion := range []string{"41.0.0", "41.0.0.1", "41.0.0-pre1"} {
		t.Run(packagesVersion, func(t *testing.T) {
			project, err := metaproj.NewMetaplayProject(".", &metaproj.ProjectConfig{SdkVersion: version.Must(version.NewVersion(packagesVersion))})
			if err != nil {
				t.Fatal(err)
			}
			_, err = sdkFilesDir(context.Background(), project)
			if err == nil || !strings.Contains(err.Error(), "is newer than this CLI supports") {
				t.Errorf("sdkFilesDir() = %v, want an error that the SDK is newer than this CLI supports", err)
			}
		})
	}
}
