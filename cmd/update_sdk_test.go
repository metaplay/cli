/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"archive/zip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/go-version"

	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/portalapi"
)

// makeSdkVersion creates a SdkVersionInfo for testing with the given version string.
// The version is canonicalized to match the behavior of the portal API client.
func makeSdkVersion(ver string) portalapi.SdkVersionInfo {
	storagePath := "/path/to/sdk"
	canonical := portalapi.CanonicalizeSdkVersion(ver)
	return portalapi.SdkVersionInfo{
		ID:           "sdk-" + canonical,
		Version:      canonical,
		StoragePath:  &storagePath,
		Downloadable: true,
	}
}

// makeSdkVersions creates a slice of SdkVersionInfo from version strings.
func makeSdkVersions(versions ...string) []portalapi.SdkVersionInfo {
	result := make([]portalapi.SdkVersionInfo, len(versions))
	for i, v := range versions {
		result[i] = makeSdkVersion(v)
	}
	return result
}

func TestJoinWithCommaAnd(t *testing.T) {
	tests := []struct {
		name     string
		input    []string
		expected string
	}{
		{"empty", []string{}, ""},
		{"single", []string{"a"}, "a"},
		{"two items", []string{"a", "b"}, "a and b"},
		{"three items", []string{"a", "b", "c"}, "a, b, and c"},
		{"four items", []string{"a", "b", "c", "d"}, "a, b, c, and d"},
		{"five items", []string{"1", "2", "3", "4", "5"}, "1, 2, 3, 4, and 5"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := joinWithCommaAnd(tc.input)
			if result != tc.expected {
				t.Errorf("joinWithCommaAnd(%v) = %q, expected %q", tc.input, result, tc.expected)
			}
		})
	}
}

func TestFormatMajorList(t *testing.T) {
	tests := []struct {
		name     string
		input    []int
		expected string
	}{
		{"empty", []int{}, ""},
		{"single", []int{35}, "35"},
		{"two", []int{35, 36}, "35 and 36"},
		{"three", []int{35, 36, 37}, "35, 36, and 37"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := formatMajorList(tc.input)
			if result != tc.expected {
				t.Errorf("formatMajorList(%v) = %q, expected %q", tc.input, result, tc.expected)
			}
		})
	}
}

func TestGetUniqueMajorVersions(t *testing.T) {
	tests := []struct {
		name     string
		versions []portalapi.SdkVersionInfo
		expected []int
	}{
		{
			name:     "empty list",
			versions: []portalapi.SdkVersionInfo{},
			expected: nil,
		},
		{
			name:     "single version",
			versions: makeSdkVersions("35.1"),
			expected: []int{35},
		},
		{
			name:     "multiple versions same major",
			versions: makeSdkVersions("35.1", "35.2", "35.3"),
			expected: []int{35},
		},
		{
			name:     "multiple majors sorted ascending",
			versions: makeSdkVersions("37.0", "35.1", "36.2"),
			expected: []int{35, 36, 37},
		},
		{
			name:     "mixed versions with duplicates",
			versions: makeSdkVersions("35.1", "36.0", "35.2", "37.1", "36.1"),
			expected: []int{35, 36, 37},
		},
		{
			name: "invalid version is skipped",
			versions: append(makeSdkVersions("35.1", "36.0"), portalapi.SdkVersionInfo{
				ID:      "invalid",
				Version: "not-a-version",
			}),
			expected: []int{35, 36},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := getUniqueMajorVersions(tc.versions)
			if !slices.Equal(result, tc.expected) {
				t.Errorf("getUniqueMajorVersions() = %v, expected %v", result, tc.expected)
			}
		})
	}
}

func TestSortVersionOptions(t *testing.T) {
	tests := []struct {
		name     string
		input    []string
		expected []string
	}{
		{
			name:     "empty slice",
			input:    []string{},
			expected: []string{},
		},
		{
			name:     "single element",
			input:    []string{"35.1"},
			expected: []string{"35.1"},
		},
		{
			name:     "already sorted descending",
			input:    []string{"35.3", "35.2", "35.1"},
			expected: []string{"35.3", "35.2", "35.1"},
		},
		{
			name:     "needs sorting ascending to descending",
			input:    []string{"35.1", "35.2", "35.3"},
			expected: []string{"35.3", "35.2", "35.1"},
		},
		{
			name:     "mixed order",
			input:    []string{"35.2", "36.1", "35.1", "36.0"},
			expected: []string{"36.1", "36.0", "35.2", "35.1"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			options := make([]sdkVersionOption, len(tc.input))
			for i, v := range tc.input {
				parsed, _ := version.NewVersion(v)
				options[i] = sdkVersionOption{
					version: &portalapi.SdkVersionInfo{Version: v},
					parsed:  parsed,
					label:   v,
				}
			}

			sortVersionOptions(options)

			result := make([]string, len(options))
			for i, opt := range options {
				result[i] = opt.label
			}

			if !slices.Equal(result, tc.expected) {
				t.Errorf("sortVersionOptions() = %v, expected %v", result, tc.expected)
			}
		})
	}
}

func TestSortVersionInfos(t *testing.T) {
	tests := []struct {
		name     string
		input    []string
		expected []string
	}{
		{
			name:     "empty slice",
			input:    []string{},
			expected: []string{},
		},
		{
			name:     "single element",
			input:    []string{"35.1"},
			expected: []string{"35.1.0"},
		},
		{
			name:     "already sorted descending",
			input:    []string{"35.3", "35.2", "35.1"},
			expected: []string{"35.3.0", "35.2.0", "35.1.0"},
		},
		{
			name:     "needs sorting ascending to descending",
			input:    []string{"35.1", "35.2", "35.3"},
			expected: []string{"35.3.0", "35.2.0", "35.1.0"},
		},
		{
			name:     "mixed majors",
			input:    []string{"34.5", "36.1", "35.0"},
			expected: []string{"36.1.0", "35.0.0", "34.5.0"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			versions := makeSdkVersions(tc.input...)

			sortVersionInfos(versions)

			result := make([]string, len(versions))
			for i, v := range versions {
				result[i] = v.Version
			}

			if !slices.Equal(result, tc.expected) {
				t.Errorf("sortVersionInfos() = %v, expected %v", result, tc.expected)
			}
		})
	}
}

func TestFindLatestInMajor(t *testing.T) {
	tests := []struct {
		name     string
		versions []portalapi.SdkVersionInfo
		major    int
		expected string // empty string means nil expected
	}{
		{
			name:     "empty list",
			versions: []portalapi.SdkVersionInfo{},
			major:    35,
			expected: "",
		},
		{
			name:     "no matching major",
			versions: makeSdkVersions("34.1", "34.2", "36.0"),
			major:    35,
			expected: "",
		},
		{
			name:     "single match",
			versions: makeSdkVersions("34.1", "35.0", "36.0"),
			major:    35,
			expected: "35.0.0",
		},
		{
			name:     "multiple matches returns highest",
			versions: makeSdkVersions("35.1", "35.3", "35.2", "34.5"),
			major:    35,
			expected: "35.3.0",
		},
		{
			name:     "handles three-part versions",
			versions: makeSdkVersions("35.1.0", "35.1.5", "35.2.0"),
			major:    35,
			expected: "35.2.0",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := findLatestInMajor(tc.versions, tc.major)
			if tc.expected == "" {
				if result != nil {
					t.Errorf("findLatestInMajor() = %v, expected nil", result.Version)
				}
			} else {
				if result == nil {
					t.Errorf("findLatestInMajor() = nil, expected %s", tc.expected)
				} else if result.Version != tc.expected {
					t.Errorf("findLatestInMajor() = %s, expected %s", result.Version, tc.expected)
				}
			}
		})
	}
}

func TestFindLatestMinorUpdate(t *testing.T) {
	tests := []struct {
		name           string
		versions       []portalapi.SdkVersionInfo
		currentMajor   int
		currentVersion string
		expected       string // empty string means nil expected
	}{
		{
			name:           "empty list",
			versions:       []portalapi.SdkVersionInfo{},
			currentMajor:   35,
			currentVersion: "35.0",
			expected:       "",
		},
		{
			name:           "no newer version in same major",
			versions:       makeSdkVersions("35.0", "35.1", "34.5"),
			currentMajor:   35,
			currentVersion: "35.1",
			expected:       "",
		},
		{
			name:           "single newer version",
			versions:       makeSdkVersions("35.0", "35.2", "34.5"),
			currentMajor:   35,
			currentVersion: "35.1",
			expected:       "35.2.0",
		},
		{
			name:           "multiple newer versions returns highest",
			versions:       makeSdkVersions("35.2", "35.4", "35.3", "34.9"),
			currentMajor:   35,
			currentVersion: "35.1",
			expected:       "35.4.0",
		},
		{
			name:           "ignores different major versions",
			versions:       makeSdkVersions("35.2", "36.5", "37.0"),
			currentMajor:   35,
			currentVersion: "35.1",
			expected:       "35.2.0",
		},
		{
			name:           "same version is not newer",
			versions:       makeSdkVersions("35.1"),
			currentMajor:   35,
			currentVersion: "35.1",
			expected:       "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			currentVersion, _ := version.NewVersion(tc.currentVersion)
			result := findLatestMinorUpdate(tc.versions, tc.currentMajor, currentVersion)
			if tc.expected == "" {
				if result != nil {
					t.Errorf("findLatestMinorUpdate() = %v, expected nil", result.Version)
				}
			} else {
				if result == nil {
					t.Errorf("findLatestMinorUpdate() = nil, expected %s", tc.expected)
				} else if result.Version != tc.expected {
					t.Errorf("findLatestMinorUpdate() = %s, expected %s", result.Version, tc.expected)
				}
			}
		})
	}
}

func TestFindLatestMajorUpdate(t *testing.T) {
	tests := []struct {
		name         string
		versions     []portalapi.SdkVersionInfo
		currentMajor int
		expected     string // empty string means nil expected
	}{
		{
			name:         "empty list",
			versions:     []portalapi.SdkVersionInfo{},
			currentMajor: 35,
			expected:     "",
		},
		{
			name:         "no higher major",
			versions:     makeSdkVersions("34.5", "35.2", "35.3"),
			currentMajor: 35,
			expected:     "",
		},
		{
			name:         "single higher major",
			versions:     makeSdkVersions("35.0", "36.1", "35.2"),
			currentMajor: 35,
			expected:     "36.1.0",
		},
		{
			name:         "multiple higher majors returns highest overall",
			versions:     makeSdkVersions("36.0", "37.2", "36.5", "38.1"),
			currentMajor: 35,
			expected:     "38.1.0",
		},
		{
			name:         "same major is not higher",
			versions:     makeSdkVersions("35.5", "35.9"),
			currentMajor: 35,
			expected:     "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := findLatestMajorUpdate(tc.versions, tc.currentMajor)
			if tc.expected == "" {
				if result != nil {
					t.Errorf("findLatestMajorUpdate() = %v, expected nil", result.Version)
				}
			} else {
				if result == nil {
					t.Errorf("findLatestMajorUpdate() = nil, expected %s", tc.expected)
				} else if result.Version != tc.expected {
					t.Errorf("findLatestMajorUpdate() = %s, expected %s", result.Version, tc.expected)
				}
			}
		})
	}
}

func TestFindLatestForMajor(t *testing.T) {
	tests := []struct {
		name     string
		versions []portalapi.SdkVersionInfo
		majorStr string
		expected string // empty string means nil expected
	}{
		{
			name:     "empty list",
			versions: []portalapi.SdkVersionInfo{},
			majorStr: "35",
			expected: "",
		},
		{
			name:     "major not found",
			versions: makeSdkVersions("34.1", "36.0"),
			majorStr: "35",
			expected: "",
		},
		{
			name:     "single match",
			versions: makeSdkVersions("34.1", "35.0", "36.0"),
			majorStr: "35",
			expected: "35.0.0",
		},
		{
			name:     "multiple matches returns highest",
			versions: makeSdkVersions("35.1", "35.3", "35.2"),
			majorStr: "35",
			expected: "35.3.0",
		},
		{
			name:     "handles string major input",
			versions: makeSdkVersions("100.1", "100.5", "100.3"),
			majorStr: "100",
			expected: "100.5.0",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := findLatestForMajor(tc.versions, tc.majorStr)
			if tc.expected == "" {
				if result != nil {
					t.Errorf("findLatestForMajor() = %v, expected nil", result.Version)
				}
			} else {
				if result == nil {
					t.Errorf("findLatestForMajor() = nil, expected %s", tc.expected)
				} else if result.Version != tc.expected {
					t.Errorf("findLatestForMajor() = %s, expected %s", result.Version, tc.expected)
				}
			}
		})
	}
}

func TestResolveTargetVersion(t *testing.T) {
	versions := makeSdkVersions("34.1", "34.2", "35.0", "35.1", "35.2", "36.0", "36.1")

	tests := []struct {
		name           string
		toVersion      string
		versions       []portalapi.SdkVersionInfo
		currentVersion string
		expected       string // empty string means error expected
		errorContains  string // substring expected in error message
	}{
		{
			name:           "malformed catalog version",
			toVersion:      "invalid",
			versions:       makeSdkVersions("invalid"),
			currentVersion: "34.2",
			errorContains:  "invalid target version",
		},
		{
			name:           "exact version match",
			toVersion:      "35.1",
			versions:       versions,
			currentVersion: "34.2",
			expected:       "35.1.0",
		},
		{
			name:           "major-only resolves to latest in major",
			toVersion:      "35",
			versions:       versions,
			currentVersion: "34.2",
			expected:       "35.2.0",
		},
		{
			name:           "major-only with higher major",
			toVersion:      "36",
			versions:       versions,
			currentVersion: "35.0",
			expected:       "36.1.0",
		},
		{
			name:           "version not found",
			toVersion:      "99.0",
			versions:       versions,
			currentVersion: "35.0",
			expected:       "",
			errorContains:  "not found",
		},
		{
			name:           "major not found",
			toVersion:      "99",
			versions:       versions,
			currentVersion: "35.0",
			expected:       "",
			errorContains:  "no SDK version found",
		},
		{
			name:           "target not newer than current exact",
			toVersion:      "35.0",
			versions:       versions,
			currentVersion: "35.1",
			expected:       "",
			errorContains:  "not newer",
		},
		{
			name:           "target not newer than current major-only",
			toVersion:      "34",
			versions:       versions,
			currentVersion: "35.0",
			expected:       "",
			errorContains:  "not newer",
		},
		{
			name:           "same version is not newer",
			toVersion:      "35.1",
			versions:       versions,
			currentVersion: "35.1",
			expected:       "",
			errorContains:  "not newer",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			currentVersion, _ := version.NewVersion(tc.currentVersion)
			result, err := resolveTargetVersion(tc.toVersion, tc.versions, currentVersion)

			if tc.expected == "" {
				if err == nil {
					t.Errorf("resolveTargetVersion() expected error containing %q, got nil", tc.errorContains)
				} else if tc.errorContains != "" && !strings.Contains(err.Error(), tc.errorContains) {
					t.Errorf("resolveTargetVersion() error = %q, expected to contain %q", err.Error(), tc.errorContains)
				}
			} else {
				if err != nil {
					t.Errorf("resolveTargetVersion() unexpected error: %v", err)
				} else if result == nil {
					t.Errorf("resolveTargetVersion() = nil, expected %s", tc.expected)
				} else if result.Version != tc.expected {
					t.Errorf("resolveTargetVersion() = %s, expected %s", result.Version, tc.expected)
				}
			}
		})
	}
}

func TestDownloadInstalledSdkAgreements(t *testing.T) {
	const versionID = "11111111-1111-4111-8111-111111111111"
	const agreementID = "22222222-2222-4222-8222-222222222222"
	const catalog = "GET /api/cli/v1/sdk/versions"
	const agreements = "GET /api/cli/v1/agreements"
	const accept = "PUT /api/cli/v1/agreements/" + agreementID
	const download = catalog + "/" + versionID + "/download"
	const pending = `{"agreements":[{"agreementId":"` + agreementID + `","name":"Terms","version":"2","url":"https://example.com/terms"}]}`

	defer tui.SetInteractiveMode(tui.IsInteractiveMode())
	tui.SetInteractiveMode(false)
	for _, tc := range []struct {
		name string
		list string
		auto bool
		want []string
	}{
		{"no consent", pending, false, []string{catalog, agreements}},
		{"explicit auto-agree", pending, true, []string{catalog, agreements, accept, download}},
		{"machine user", `{"agreements":[]}`, false, []string{catalog, agreements, download}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				request := r.Method + " " + r.RequestURI
				got = append(got, request)
				switch request {
				case catalog:
					_, _ = fmt.Fprint(w, `{"versions":[{"versionId":"`+versionID+`","version":"36","name":"Installed","isPublic":true,"isTestAsset":false,"createdAt":"","description":null,"storagePath":"sdk.zip","releaseNotesUrl":null,"releaseDate":null,"downloadable":true}]}`)
				case agreements:
					_, _ = fmt.Fprint(w, tc.list)
				case accept:
					_, _ = fmt.Fprint(w, `{"agreementId":"`+agreementID+`"}`)
				case download:
					w.Header().Set("Content-Type", "application/zip")
					if err := zip.NewWriter(w).Close(); err != nil {
						t.Error(err)
					}
				default:
					http.NotFound(w, r)
				}
			}))
			previous := common.PortalBaseURL
			defer func() { common.PortalBaseURL = previous }()
			common.PortalBaseURL = server.URL
			opts := updateSdkOpts{flagAutoAgreeContracts: tc.auto}
			client := portalapi.NewClient(&auth.TokenSet{AccessToken: "test-token"})
			path, err := opts.downloadInstalledSdk(t.Context(), client, "36.0.0")
			server.Close()
			if path != "" {
				defer func() { _ = os.Remove(path) }()
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("requests %v, want %v (error %v)", got, tc.want, err)
			}
			if tc.want[len(tc.want)-1] == download {
				if err != nil || path == "" {
					t.Fatalf("expected archive, got %q, %v", path, err)
				}
			} else if err == nil || path != "" {
				t.Fatalf("expected consent failure, got %q, %v", path, err)
			}
		})
	}
}
