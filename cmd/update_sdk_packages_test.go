/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/go-version"

	"github.com/metaplay/cli/pkg/portalapi"
)

// The SDK version is replaced in place, keeping the rest of the file as it is.
func TestReplacedFileContent_SdkVersions(t *testing.T) {
	testCases := []struct {
		name        string
		content     string
		isProps     bool
		want        string
		wantUpdated bool
		wantErr     string
	}{
		{
			name:        "quoted sdkVersion",
			content:     "projectID: test\nsdkVersion: \"40.0.0\"\nbackendDir: Backend\n",
			want:        "projectID: test\nsdkVersion: \"41.0.0\"\nbackendDir: Backend\n",
			wantUpdated: true,
		},
		{
			name:        "unquoted sdkVersion with a comment and CRLF",
			content:     "projectID: test\r\nsdkVersion: 40.0.0 # the SDK\r\nbackendDir: Backend\r\n",
			want:        "projectID: test\r\nsdkVersion: \"41.0.0\" # the SDK\r\nbackendDir: Backend\r\n",
			wantUpdated: true,
		},
		{
			name:        "sdkVersion at the end of a file without a newline",
			content:     "projectID: test\nsdkVersion: '40.0.0'",
			want:        "projectID: test\nsdkVersion: \"41.0.0\"",
			wantUpdated: true,
		},
		{
			name:    "no sdkVersion",
			content: "projectID: test\nsdkRootDir: MetaplaySDK\n",
		},
		{
			name:    "sdkVersion with a tag",
			content: "projectID: test\nsdkVersion: !!str 40.0.0\n",
		},
		{
			name:    "sdkVersion with a space before the colon",
			content: "projectID: test\nsdkVersion : 40.0.0\n",
		},
		{
			name:        "MetaplaySDKVersion",
			isProps:     true,
			content:     "<Project>\n  <PropertyGroup>\n    <MetaplaySDKVersion>40.0.0</MetaplaySDKVersion>\n  </PropertyGroup>\n</Project>\n",
			want:        "<Project>\n  <PropertyGroup>\n    <MetaplaySDKVersion>41.0.0</MetaplaySDKVersion>\n  </PropertyGroup>\n</Project>\n",
			wantUpdated: true,
		},
		{
			name:    "MetaplaySDKVersion twice",
			isProps: true,
			content: "<MetaplaySDKVersion>40.0.0</MetaplaySDKVersion><MetaplaySDKVersion>40.0.0</MetaplaySDKVersion>",
			wantErr: "has 2 matches",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			pattern, value := projectSdkVersionPattern, `"41.0.0"`
			if tc.isProps {
				pattern, value = propsSdkVersionPattern, "41.0.0"
			}

			got, updated, err := replacedFileContent(path, pattern, value)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("replacedFileContent() error = %v, want one containing %q", err, tc.wantErr)
				}
			} else if err != nil || updated != tc.wantUpdated {
				t.Errorf("replacedFileContent() = %v, %v, want %v", updated, err, tc.wantUpdated)
			}
			if string(got) != tc.want {
				t.Errorf("content = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReplacedFileContent_MissingFile(t *testing.T) {
	_, updated, err := replacedFileContent(filepath.Join(t.TempDir(), "Directory.Build.props"), propsSdkVersionPattern, "")
	if err != nil || updated {
		t.Errorf("replacedFileContent() = %v, %v, want false, nil", updated, err)
	}
}

// A major version names its latest release, which can be the project's own: then the update is to a
// newer publish of its packages.
func TestResolvePackagesTargetVersion(t *testing.T) {
	testCases := []struct {
		name      string
		versions  []string
		toVersion string
		want      string
		wantErr   string
	}{
		{name: "major version with a newer release", versions: []string{"40.0.0", "40.3.0", "41.0.0"}, toVersion: "40", want: "40.3.0"},
		{name: "major version whose latest release is the current one", versions: []string{"39.1.0", "40.0.0"}, toVersion: "40", want: "40.0.0"},
		{name: "the current release", versions: []string{"40.0.0", "40.3.0"}, toVersion: "40.0", want: "40.0.0"},
		{name: "a newer release", versions: []string{"40.0.0", "40.3.0"}, toVersion: "40.3.0", want: "40.3.0"},
		{name: "an older release", versions: []string{"39.1.0", "40.0.0"}, toVersion: "39.1.0", wantErr: "not newer"},
		{name: "an unknown major version", versions: []string{"40.0.0"}, toVersion: "42", wantErr: "no SDK version found"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			versions := makeSdkVersions(tc.versions...)
			var currentInfo *portalapi.SdkVersionInfo
			for i := range versions {
				if versions[i].Version == "40.0.0" {
					currentInfo = &versions[i]
				}
			}
			got, err := resolvePackagesTargetVersion(tc.toVersion, versions, currentInfo, version.Must(version.NewVersion("40.0.0")))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("resolvePackagesTargetVersion() error = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got == nil || got.Version != tc.want {
				t.Errorf("resolvePackagesTargetVersion() = %v, %v, want %s", got, err, tc.want)
			}
		})
	}
}
