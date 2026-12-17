/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package metaproj

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/go-version"
)

// A project has exactly one of sdkRootDir and sdkVersion, and sdkVersion is a package version. A
// project on the packages builds its server image from its root, with its backend and shared code in it.
func TestValidateProjectConfig_SdkFields(t *testing.T) {
	testCases := []struct {
		name          string
		sdkRootDir    string
		sdkVersion    string
		buildRootDir  string // default "."
		sharedCodeDir string
		wantErr       string // empty: no error about the SDK fields
	}{
		{name: "sources", sdkRootDir: "MetaplaySDK"},
		{name: "packages", sdkVersion: "40.0.0"},
		{name: "prerelease packages", sdkVersion: "40.0.0-pre.1"},
		{name: "second publish", sdkVersion: "40.0.0.1"},
		{name: "second publish of prerelease packages", sdkVersion: "40.0.0.1-rc.1"},
		{name: "five parts", sdkVersion: "40.0.0.1.2", wantErr: "invalid sdkVersion"},
		{name: "both", sdkRootDir: "MetaplaySDK", sdkVersion: "40.0.0", wantErr: "both 'sdkRootDir' and 'sdkVersion' are set"},
		{name: "neither", wantErr: "required field 'sdkRootDir' or 'sdkVersion' is missing"},
		{name: "major only", sdkVersion: "40", wantErr: "invalid sdkVersion"},
		{name: "sources above the project", sdkRootDir: "../../MetaplaySDK", buildRootDir: "../..", sharedCodeDir: "../Shared"},
		{name: "packages with a build root above the project", sdkVersion: "40.0.0", buildRootDir: "../..", wantErr: "buildRootDir ('../..') must be '.'"},
		{name: "packages with shared code above the project", sdkVersion: "40.0.0", sharedCodeDir: "../Shared", wantErr: "field 'sharedCodeDir' ('../Shared') must be inside the project root"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			buildRootDir := tc.buildRootDir
			if buildRootDir == "" {
				buildRootDir = "."
			}
			config := &ProjectConfig{ProjectHumanID: "test-project", BuildRootDir: buildRootDir, SdkRootDir: tc.sdkRootDir, SharedCodeDir: tc.sharedCodeDir}
			if tc.sdkVersion != "" {
				config.SdkVersion = version.Must(version.NewVersion(tc.sdkVersion))
			}
			// The build root must exist, also above the project directory.
			projectDir := filepath.Join(t.TempDir(), "a", "b")
			if err := os.MkdirAll(projectDir, 0o755); err != nil {
				t.Fatal(err)
			}
			err := ValidateProjectConfig(projectDir, config)

			// The checks after the SDK fields fail on this minimal config: only an error about the SDK
			// fields is of interest.
			isSdkFieldError := err != nil && (strings.Contains(err.Error(), "sdkRootDir") || strings.Contains(err.Error(), "sdkVersion") ||
				strings.Contains(err.Error(), "project root"))
			if tc.wantErr == "" {
				if isSdkFieldError {
					t.Errorf("ValidateProjectConfig() = %v, want no error about the SDK fields", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("ValidateProjectConfig() = %v, want an error containing %q", err, tc.wantErr)
			}
		})
	}
}

// A project on the SDK's packages has its SDK version from metaplay-project.yaml, and no SDK
// sources to read version.yaml from.
func TestSdkPackagesProject(t *testing.T) {
	sdkVersion := version.Must(version.NewVersion("40.0.0"))
	project, err := NewMetaplayProject(".", &ProjectConfig{SdkVersion: sdkVersion})
	if err != nil {
		t.Fatal(err)
	}
	if !project.UsesSdkPackages() {
		t.Error("UsesSdkPackages() = false, want true")
	}
	if got, err := project.SdkVersion(); err != nil || !got.Equal(sdkVersion) {
		t.Errorf("SdkVersion() = %v, %v, want %v", got, err, sdkVersion)
	}
	if _, err := project.SdkMetadata(); err == nil || !strings.Contains(err.Error(), "NuGet packages") {
		t.Errorf("SdkMetadata() error = %v, want the error about the SDK's sources", err)
	}
}

// The packages at X.Y.Z and X.Y.Z.R are of the SDK release X.Y.Z, with the same pre-release label.
func TestSdkReleaseOfPackages(t *testing.T) {
	for packages, want := range map[string]string{
		"40.0.0":           "40.0.0",
		"40.0.0.3":         "40.0.0",
		"40.0.1":           "40.0.1",
		"40.1.2.1-rc.1":    "40.1.2-rc.1",
		"40.0.0.1-pre.dev": "40.0.0-pre.dev",
	} {
		got := SdkReleaseOfPackages(version.Must(version.NewVersion(packages)))
		if !got.Equal(version.Must(version.NewVersion(want))) || got.String() != want {
			t.Errorf("SdkReleaseOfPackages(%s) = %s, want %s", packages, got, want)
		}
	}
}
