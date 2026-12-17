/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The SDK version is replaced in place, keeping the rest of the file as it is.
func TestReplaceInFile_SdkVersions(t *testing.T) {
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
			content:     "projectID: test\r\nsdkVersion: 40.0.0 # the SDK\r\n",
			want:        "projectID: test\r\nsdkVersion: \"41.0.0\" # the SDK\r\n",
			wantUpdated: true,
		},
		{
			name:    "no sdkVersion",
			content: "projectID: test\nsdkRootDir: MetaplaySDK\n",
			want:    "projectID: test\nsdkRootDir: MetaplaySDK\n",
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
			want:    "<MetaplaySDKVersion>40.0.0</MetaplaySDKVersion><MetaplaySDKVersion>40.0.0</MetaplaySDKVersion>",
			wantErr: "has 2 matches",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			pattern, replacement := projectSdkVersionPattern, `sdkVersion: "41.0.0"`
			if tc.isProps {
				pattern, replacement = propsSdkVersionPattern, "<MetaplaySDKVersion>41.0.0</MetaplaySDKVersion>"
			}

			updated, err := replaceInFile(path, pattern, replacement)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("replaceInFile() error = %v, want one containing %q", err, tc.wantErr)
				}
			} else if err != nil || updated != tc.wantUpdated {
				t.Errorf("replaceInFile() = %v, %v, want %v", updated, err, tc.wantUpdated)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("file content = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReplaceInFile_MissingFile(t *testing.T) {
	updated, err := replaceInFile(filepath.Join(t.TempDir(), "Directory.Build.props"), propsSdkVersionPattern, "")
	if err != nil || updated {
		t.Errorf("replaceInFile() = %v, %v, want false, nil", updated, err)
	}
}
