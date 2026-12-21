/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/go-version"
)

// The latest publish of a release is the highest revision of its version that each of the SDK's
// packages has, with the release's own pre-release label.
func TestLatestSdkPackagesVersion(t *testing.T) {
	all := []string{"39.1.0", "40.0.0", "40.0.0.1", "40.0.0.2", "40.0.1", "40.0.0-rc.1", "40.0.0.1-rc.1", "40.0.0.3-rc.2", "40.1.0"}
	testCases := []struct {
		name    string
		release string
		missing map[string]string // a version that one package lacks
		want    string            // empty: none
	}{
		{name: "latest publish", release: "40.0.0", want: "40.0.0.2"},
		{name: "publish that failed part way", release: "40.0.0", missing: map[string]string{"metaplay.server": "40.0.0.2"}, want: "40.0.0.1"},
		{name: "first publish that failed part way", release: "40.0.0", missing: map[string]string{"metaplay.client": "40.0.0.2", "metaplay.core": "40.0.0.1"}, want: "40.0.0"},
		{name: "pre-release", release: "40.0.0-rc.1", want: "40.0.0.1-rc.1"},
		{name: "patch release", release: "40.0.1", want: "40.0.1"},
		{name: "first publish only", release: "40.1.0", want: "40.1.0"},
		{name: "no packages", release: "41.0.0"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/"), "/index.json")
				if !ok || id != strings.ToLower(id) {
					http.NotFound(w, r)
					return
				}
				var versions []string
				for _, v := range all {
					if tc.missing[id] != v {
						versions = append(versions, v)
					}
				}
				_ = json.NewEncoder(w).Encode(map[string][]string{"versions": versions})
			}))
			defer server.Close()

			got, err := latestSdkPackagesVersion(context.Background(), server.URL, version.Must(version.NewVersion(tc.release)))
			if err != nil {
				t.Fatal(err)
			}
			gotStr := ""
			if got != nil {
				gotStr = got.Original()
			}
			if gotStr != tc.want {
				t.Errorf("latestSdkPackagesVersion(%s) = %q, want %q", tc.release, gotStr, tc.want)
			}
		})
	}
}

// A package that the feed doesn't have has no versions.
func TestNugetPackageVersions_NotFound(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	versions, err := nugetPackageVersions(context.Background(), server.URL, "Metaplay.Core")
	if err != nil || len(versions) != 0 {
		t.Errorf("nugetPackageVersions() = %v, %v, want none", versions, err)
	}
}
