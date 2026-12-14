/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/portalapi"
)

func checkCommandJSON(t *testing.T, want string, run func() error) {
	t.Helper()
	stdout, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdout.Close() }()
	previous := log.Logger
	log.Logger = zerolog.New(&coloredLineConsoleWriter{Out: stdout}).Level(zerolog.InfoLevel)
	defer func() { log.Logger = previous }()
	if err := run(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(stdout.Name())
	if err != nil {
		t.Fatal(err)
	}
	var expected bytes.Buffer
	if err := json.Indent(&expected, []byte(want), "", "  "); err != nil {
		t.Fatal(err)
	}
	expected.WriteByte('\n')
	if !bytes.Equal(got, expected.Bytes()) {
		t.Errorf("json = %s\nwant   %s", got, expected.String())
	}
}

func TestGetSdkVersionsOpts_RunWithClient_JSON(t *testing.T) {
	const unavailable = `{"versionId":"00000000-0000-0000-0000-000000000000","version":"36","name":"","storagePath":"old.zip",
 "downloadable":false,"description":null,"isPublic":false,"isTestAsset":false,"releaseDate":null,"releaseNotesUrl":null,"createdAt":""}`
	const response = `{"versions":[
 {"versionId":"aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa","version":"v34.2","name":"Earlier","storagePath":"","extra":"ignore",
 "downloadable":true,"description":null,"isPublic":false,"isTestAsset":false,"releaseDate":null,"releaseNotesUrl":null,"createdAt":""},
 ` + unavailable + `,
 {"versionId":"bbbbbbbb-bbbb-4bbb-bbbb-bbbbbbbbbbbb","version":"34.10","name":"Latest","description":"First\nSecond","isPublic":true,
 "isTestAsset":true,"releaseDate":"2025-03-01","releaseNotesUrl":"https://example.com/notes",
 "storagePath":"sdk/latest.zip","downloadable":true,"createdAt":"2025-02-28T12:00:00Z"}
 ]}`
	const want = `[{"id":"bbbbbbbb-bbbb-4bbb-bbbb-bbbbbbbbbbbb","version":"34.10.0","name":"Latest","description":"First\nSecond",` +
		`"is_public":true,"is_test_asset":true,"release_date":"2025-03-01","release_notes_url":"https://example.com/notes",` +
		`"storage_path":"sdk/latest.zip","created_at":"2025-02-28T12:00:00Z"},` +
		`{"id":"aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa","version":"34.2.0","name":"Earlier","description":null,"is_public":false,"is_test_asset":false,` +
		`"release_date":null,"release_notes_url":null,"storage_path":"","created_at":""}]`
	for _, tc := range []struct{ name, response, want string }{
		{"downloadable versions", response, want},
		{"no downloads", `{"versions":[` + unavailable + `]}`, "null"},
		{"empty", `{"versions":[]}`, "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.response))
			}))
			defer server.Close()
			previous := common.PortalBaseURL
			common.PortalBaseURL = server.URL
			defer func() { common.PortalBaseURL = previous }()
			client := portalapi.NewClient(&auth.TokenSet{AccessToken: "test-token"})
			opts := getSdkVersionsOpts{flagFormat: "json"}
			checkCommandJSON(t, tc.want, func() error { return opts.runWithClient(client) })
		})
	}
}

func TestGetServerInfoOpts_PrintServerInfo_JSON(t *testing.T) {
	const response = `{"environments":[{"environmentUuid":"11111111-1111-4111-8111-111111111111","projectUuid":"22222222-2222-4222-8222-222222222222","name":"Demo","url":"https://example.com",
		"createdAt":"2025-03-01T00:00:00Z","environmentType":"staging","environmentId":"demo-stage",
		"envDomain":"demo.example.com","stackDomain":"stack.example.com","hostingType":"self-hosted","extra":"ignore"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/api/cli/v1/environments?environmentId=demo-stage&stackDomain=stack.example.com" {
			t.Errorf("unexpected request %s", r.RequestURI)
		}
		_, _ = w.Write([]byte(response))
	}))
	defer server.Close()
	previous := common.PortalBaseURL
	common.PortalBaseURL = server.URL
	defer func() { common.PortalBaseURL = previous }()
	client := portalapi.NewClient(&auth.TokenSet{AccessToken: "test-token"})
	env, err := client.FetchEnvironmentInfoByHumanID("demo-stage", "stack.example.com")
	if err != nil {
		t.Fatal(err)
	}
	info := newServerInfo(env, &helmReleaseInfo{Name: "game", Revision: 2}, &deploymentImageInfo{ImageTag: "latest"})
	const want = `{"portal_info":{"id":"11111111-1111-4111-8111-111111111111","project_id":"22222222-2222-4222-8222-222222222222","name":"Demo","url":"https://example.com",` +
		`"created_at":"2025-03-01T00:00:00Z","type":"staging","human_id":"demo-stage",` +
		`"env_domain":"demo.example.com","stack_domain":"stack.example.com","hosting_type":"self-hosted"},` +
		`"helm_release":{"name":"game","status":"","chart_name":"","chart_version":"","namespace":"","last_deployed":"0001-01-01T00:00:00Z","revision":2},` +
		`"image_info":{"tag":"latest","build_number":"","commit_id":"","sdk_version":"","creation_time":"0001-01-01T00:00:00Z"}}`
	for _, tc := range []struct {
		name string
		info *serverInfo
		want string
	}{
		{"deployed", info, want},
		{"empty", newServerInfo(nil, nil, nil), `{"portal_info":null,"helm_release":null,"image_info":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := getServerInfoOpts{flagFormat: "json"}
			checkCommandJSON(t, tc.want, func() error { return opts.printServerInfo(tc.info) })
		})
	}
}

// The decoder already ignores unknown fields. Guard against serializing
// Portal types directly even while their JSON matches the command output.
func TestPortalOutputTypes(t *testing.T) {
	if reflect.TypeOf(sdkVersionList(nil)) == reflect.TypeOf([]portalapi.SdkVersionInfo(nil)) {
		t.Fatal("SDK version output uses the Portal response type")
	}
	if reflect.TypeOf(serverInfo{}.PortalInfo) == reflect.TypeOf((*portalapi.EnvironmentInfo)(nil)) {
		t.Fatal("portal_info uses the Portal response type")
	}
}

func TestOrgListItems_Empty(t *testing.T) {
	out, err := json.Marshal(orgListItems(nil))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "[]" {
		t.Errorf("json = %s, want []", out)
	}
}
