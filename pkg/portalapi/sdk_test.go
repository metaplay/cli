/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/metaplay/cli/pkg/metahttp"
)

const sdkID = "9caf5205-b2b7-473a-8374-79c048bf2520"
const sdkRow = `{"versionId":"` + sdkID + `","name":"Earlier","version":"36.1","isPublic":false,"isTestAsset":false,"createdAt":"","description":null,"storagePath":null,"releaseNotesUrl":null,"releaseDate":null,"downloadable":true}`

func TestSdkSelection(t *testing.T) {
	const latestID = "00000000-0000-0000-0000-000000000000"
	latest := strings.NewReplacer(sdkID, latestID, "Earlier", "36", "36.1", "36.10").Replace(sdkRow)
	unavailable := strings.NewReplacer(sdkID, "ffffffff-ffff-ffff-ffff-ffffffffffff", "36.1", "36.11", "true", "false").Replace(sdkRow)
	client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected request %v", r)
		}
		switch r.RequestURI {
		case "/api/cli/v1/sdk/versions":
			_, _ = fmt.Fprintf(w, `{"versions":[%s,%s,%s]}`, sdkRow, unavailable, latest)
		case "/api/cli/v1/sdk/versions/latest":
			_, _ = io.WriteString(w, latest)
		default:
			t.Errorf("unexpected path %s", r.RequestURI)
			http.NotFound(w, r)
		}
	})
	v, err := client.GetLatestSdkVersionInfo()
	if err != nil || v.ID != latestID || v.Version != "36.10.0" || v.StoragePath != nil || !v.Downloadable {
		t.Fatalf("latest: %+v %v", v, err)
	}
	for input, id := range map[string]string{"36": latestID, "36.1": sdkID, "36.1.0": sdkID, "Earlier": sdkID} {
		got, err := client.FindSdkVersionByVersionOrName(input)
		if err != nil || got == nil || got.ID != id {
			t.Errorf("%s: %+v %v", input, got, err)
		}
	}
	if _, err := client.FindSdkVersionByVersionOrName("36.11"); err == nil {
		t.Error("accepted unavailable SDK")
	}
}

func TestSdkRequiredFields(t *testing.T) {
	for _, replace := range [][2]string{
		{`"name":"Earlier",`, ""},
		{`"createdAt":""`, `"createdAt":null`},
		{`"isPublic":false,`, ""},
		{`"isTestAsset":false`, `"isTestAsset":null`},
		{`"downloadable":true`, `"downloadable":null`},
		{`"storagePath":null,`, ""},
		{`"releaseDate":null,`, ""},
		{`"versionId"`, `"VersionId"`},
		{sdkID, "invalid"},
	} {
		row := strings.Replace(sdkRow, replace[0], replace[1], 1)
		client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/latest") {
				_, _ = io.WriteString(w, row)
			} else {
				_, _ = fmt.Fprintf(w, `{"versions":[%s]}`, row)
			}
		})
		if _, err := client.GetLatestSdkVersionInfo(); err == nil {
			t.Errorf("latest accepted %s", row)
		}
		if _, err := client.GetSdkVersions(); err == nil {
			t.Errorf("catalog accepted %s", row)
		}
	}
}

func TestSdkDownloadRetry(t *testing.T) {
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	entry, err := writer.Create("MetaplaySDK/version.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(entry, "sdkVersion: 36.1"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected request %v", r)
		}
		if r.RequestURI == "/api/cli/v1/sdk/versions" {
			_, _ = fmt.Fprintf(w, `{"versions":[%s]}`, sdkRow)
			return
		}
		if r.RequestURI != "/api/cli/v1/sdk/versions/"+sdkID+"/download" {
			t.Errorf("unexpected path %s", r.RequestURI)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		if attempts.Add(1) == 1 {
			w.Header().Set("Content-Length", "8192")
			_, _ = io.WriteString(w, strings.Repeat("x", 4096))
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
		_, _ = w.Write(buf.Bytes())
	})
	row, err := client.FindSdkVersionByVersionOrName("36")
	if err != nil || row == nil {
		t.Fatalf("selection: %v", err)
	}
	var downloaded, total int64
	path, err := client.DownloadSdkByVersionID(t.TempDir(), row.ID, func(n, size int64) { downloaded, total = n, size })
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, buf.Bytes()) || attempts.Load() != 2 || downloaded != int64(buf.Len()) || total != downloaded {
		t.Errorf("download: %v, attempts %d, progress %d/%d", err, attempts.Load(), downloaded, total)
	}
}

func TestSdkDownloadErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		typed  bool
	}{
		{403, "AGREEMENT_REQUIRED", true},
		{403, "SDK_ARCHIVE_UNAVAILABLE", true},
		{404, "SDK_ARCHIVE_NOT_FOUND", true},
		{404, "SDK_VERSION_NOT_FOUND", true},
		{403, "UNKNOWN", false},
		{404, "UNKNOWN", false},
		{403, "", false},
		{404, "", false},
		{200, "", false},
	} {
		var calls atomic.Int32
		client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(tc.status)
			if tc.code == "" {
				_, _ = io.WriteString(w, "<html>private</html>")
				return
			}
			_, _ = fmt.Fprintf(w, `{"code":%q,"message":"private"}`, tc.code)
		})
		dir := t.TempDir()
		path, err := client.DownloadSdkByVersionID(dir, sdkID, nil)
		var api *CLIAPIError
		var httpErr *metahttp.HTTPError
		if err == nil || path != "" || calls.Load() != 1 || strings.Contains(err.Error(), "private") || errors.As(err, &api) != tc.typed || tc.typed && api.Code != tc.code {
			t.Errorf("%+v: %s %v", tc, path, err)
		}
		if tc.status != 200 && (!errors.As(err, &httpErr) || httpErr.StatusCode != tc.status) {
			t.Errorf("missing HTTP status: %v", err)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Errorf("files remaining: %v, %v", files, err)
		}
	}
}
