/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package metaproj

import (
	"strings"
	"testing"

	"github.com/hashicorp/go-version"
)

// A project has exactly one of sdkRootDir and sdkVersion, and sdkVersion is a package version.
func TestValidateProjectConfig_SdkFields(t *testing.T) {
	testCases := []struct {
		name       string
		sdkRootDir string
		sdkVersion string
		wantErr    string // empty: no error about the SDK fields
	}{
		{name: "sources", sdkRootDir: "MetaplaySDK"},
		{name: "packages", sdkVersion: "40.0.0"},
		{name: "prerelease packages", sdkVersion: "40.0.0-pre.1"},
		{name: "both", sdkRootDir: "MetaplaySDK", sdkVersion: "40.0.0", wantErr: "both 'sdkRootDir' and 'sdkVersion' are set"},
		{name: "neither", wantErr: "required field 'sdkRootDir' or 'sdkVersion' is missing"},
		{name: "major only", sdkVersion: "40", wantErr: "invalid sdkVersion"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			config := &ProjectConfig{ProjectHumanID: "test-project", BuildRootDir: ".", SdkRootDir: tc.sdkRootDir}
			if tc.sdkVersion != "" {
				config.SdkVersion = version.Must(version.NewVersion(tc.sdkVersion))
			}
			err := ValidateProjectConfig(t.TempDir(), config)

			// The checks after the SDK fields fail on this minimal config: only an error about the SDK
			// fields is of interest.
			isSdkFieldError := err != nil && (strings.Contains(err.Error(), "sdkRootDir") || strings.Contains(err.Error(), "sdkVersion"))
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
