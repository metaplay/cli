/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/metaplay/cli/internal/interrupt"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/common"
)

// Exercise Cobra, authentication, diagnostics and the real exit status together.
func TestEnvironmentCommandProcess(t *testing.T) {
	mode := os.Getenv("METAPLAY_TEST_ENV_COMMAND")
	if mode == "" {
		t.Skip("subprocess only")
	}
	keyring.MockInit()
	if mode == "signed-in" {
		provider, err := auth.NewDefaultAuthProvider()
		if err != nil {
			t.Fatal(err)
		}
		logIn(t, provider, time.Now().Add(time.Hour))
	}
	os.Args = append([]string{"metaplay", "--skip-version-check", "--color=no"}, os.Args[slices.Index(os.Args, "--")+1:]...)
	ctx, stop := interrupt.NotifyContext(t.Context(), nil)
	ExecuteContext(ctx)
	stop()
	os.Exit(0)
}

const (
	liveProject   = "11111111-1111-4111-8111-111111111111"
	liveEnv       = "22222222-2222-4222-8222-222222222222"
	statusPath    = "/api/cli/v1/projects/" + liveProject + "/environment-status"
	inspectPath   = "/api/cli/v1/environments/" + liveEnv
	discoveryPath = "/tenant/v1/blue-game-dev/capabilities"
	stackPath     = "/v0/deployments/blue-game-dev"
	liveRow       = `{"projectUuid":"` + liveProject + `","projectId":"blue-game","environmentUuid":"` + liveEnv + `",
 "environmentId":"blue-game-dev","name":"Dev","family":"development","size":"small","stackDomain":"test.example",
 "hostingType":"metaplay-hosted","environmentType":"development","lifecycle":"active","portalUrl":"https://example.com/env",
 "infrastructure":{"status":"ready"},"deployment":{"status":"absent"},
 "actions":{"editEnvironment":{"available":false},"manageMembers":{"available":false},"manageDeployment":{"available":false}}}`
	liveOverview = `{"projectUuid":"` + liveProject + `","projectId":"blue-game","portalUrl":"https://example.com/project",
 "environments":[` + liveRow + `],"createEnvironment":{"available":true},
 "creationOptions":[{"optionId":"small-option","source":"soldItem","family":"development","size":"small","availableCount":2,"blockers":[]}]}`
	stackDetails = `{"deployment":{"admin_hostname":"admin.example","server_hostname":"game.example","server_ports":[9339],"aws_region":"eu-west-1","s3_bucket_private":"private-bucket"},
 "oauth2_client":{"client_secret":"private-value","additional_scopes":[]},"observability":{"loki_password":"private-value","prometheus_password":"private-value"},"format":"legacy"}`
	// v1StackDetails is stackDetails as the v1 route serves the same record.
	v1StackDetails = `{"adminHostname":"admin.example","serverHostname":"game.example","serverPorts":[9339],"awsRegion":"eu-west-1",
 "s3BucketPrivate":"private-bucket","oauthClientSecret":"private-value","lokiPassword":"private-value","prometheusPassword":"private-value",
 "format":"legacy","oauthAdditionalScopes":[]}`
)

type commandFixture struct {
	status int
	body   string
}

func runEnvironmentCommand(t *testing.T, args string, replies map[string]commandFixture, exit int, signedOut bool) string {
	t.Helper()
	var mu sync.Mutex
	calls := make(map[string]int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := r.RequestURI
		calls[path]++
		response, ok := replies[path]
		method := http.MethodGet
		if strings.HasPrefix(path, "/v0/credentials/") {
			method = http.MethodPost
		}
		if !ok || r.Method != method || r.Header.Get("Authorization") == "" {
			t.Errorf("unexpected request %s %s", r.Method, path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if response.status == http.StatusFound {
			w.Header().Set("Location", "/elsewhere?signature=private-value")
		}
		w.WriteHeader(response.status)
		_, _ = io.WriteString(w, response.body)
	}))
	defer server.Close()
	stdout := executeEnvironmentCommand(t, server.URL, "get "+args, exit, signedOut)
	mu.Lock()
	defer mu.Unlock()
	for path := range replies {
		want := 1
		if _, kube := replies["/v0/credentials/blue-game-dev/k8s"]; kube && path == discoveryPath {
			want++ // Both deployment details and kube credentials negotiate their route.
		}
		if calls[path] != want {
			t.Errorf("%s requested %d times", path, calls[path])
		}
	}
	return stdout
}

func executeEnvironmentCommand(t *testing.T, portalURL, args string, exit int, signedOut bool) string {
	t.Helper()
	useAuthProvider(t, time.Now().Add(time.Hour))
	mode := "signed-in"
	if signedOut {
		mode = "signed-out"
	}
	cli := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestEnvironmentCommandProcess$", "--"}, strings.Fields(args)...)...)
	cli.Dir = t.TempDir()
	cli.Env = append(os.Environ(), "METAPLAY_TEST_ENV_COMMAND="+mode, common.PortalBaseURLEnvVar+"="+portalURL, "METAPLAYCLI_STACKAPI_BASEURL="+portalURL)
	var stderr bytes.Buffer
	cli.Stderr = &stderr
	stdout, err := cli.Output()
	if cli.ProcessState == nil || cli.ProcessState.ExitCode() != exit {
		t.Fatalf("%s: expected exit %d, got %v\nstdout %s\nstderr %s", args, exit, err, stdout, stderr.String())
	}
	if strings.Contains(stderr.String(), "private-value") {
		t.Error("sensitive value in diagnostics")
	}
	if stderr.Len() == 0 || (exit != 2 && !strings.Contains(stderr.String(), portalURL)) {
		t.Errorf("missing portal diagnostic: %s", stderr.String())
	}
	if strings.Contains(args, "--format=json") {
		for _, prompt := range []string{"[y/N]", "Enter to cancel", "Select Environment Option"} {
			if strings.Contains(stderr.String(), prompt) {
				t.Errorf("unexpected prompt: %s", stderr.String())
			}
		}
	}
	if entries, err := os.ReadDir(cli.Dir); err != nil || len(entries) > 0 {
		t.Errorf("command changed working directory: %v, %v", entries, err)
	}
	return string(stdout)
}

func TestGetEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		replies    map[string]commandFixture
		exit       int
		want       []string
	}{
		{"overview", "env --project-uuid " + liveProject, map[string]commandFixture{statusPath: {200, liveOverview}}, 0, []string{`"environments":[`, liveEnv, `"status":"absent"`}},
		{"available", "environment --available --project-uuid " + liveProject, map[string]commandFixture{statusPath: {200, liveOverview}}, 0, []string{`"optionId":"small-option"`, `"availableCount":2`}},
		{"inspect", "env " + liveEnv, map[string]commandFixture{inspectPath: {200, liveRow}}, 0, []string{liveEnv, liveProject, `"partial":false`}},
		{"details", "environment " + liveEnv + " --details", map[string]commandFixture{inspectPath: {200, liveRow}, discoveryPath: {404, ""}, stackPath: {200, stackDetails}}, 0, []string{`"serverPorts":[9339]`, "game.example", `"partial":false`}},
		{"v1 details", "env " + liveEnv + " --details", map[string]commandFixture{inspectPath: {200, liveRow}, discoveryPath: {200, `{"capabilities":{"tenantDeployment":["v1"]}}`}, "/tenant/v1/blue-game-dev/deployment": {200, `{"serverHostname":"game.example","serverPorts":[9339]}`}}, 0, []string{"game.example", `"partial":false`}},
		{"v1 failed", "env " + liveEnv + " --details", map[string]commandFixture{inspectPath: {200, liveRow}, discoveryPath: {200, `{"capabilities":{"tenantDeployment":["v1"]}}`}, "/tenant/v1/blue-game-dev/deployment": {404, "private-value"}}, 0, []string{`"partial":true`}},
		{"redirected stack", "env " + liveEnv + " --details", map[string]commandFixture{inspectPath: {200, liveRow}, discoveryPath: {404, ""}, stackPath: {302, ""}}, 0, []string{`"partial":true`, `"reason":"unavailable"`}},
		{"restricted discovery", "env " + liveEnv + " --details", map[string]commandFixture{inspectPath: {200, liveRow}, discoveryPath: {403, "private-value"}}, 0, []string{`"partial":true`, `"reason":"restricted"`, liveEnv}},
		{"restricted stack", "env " + liveEnv + " --details", map[string]commandFixture{inspectPath: {200, liveRow}, discoveryPath: {404, ""}, stackPath: {403, "private-value"}}, 0, []string{`"partial":true`, `"reason":"restricted"`, liveEnv}},
		{"forbidden", "env " + liveEnv, map[string]commandFixture{inspectPath: {403, `{"code":"FORBIDDEN","message":"private-value","supportUrl":"https://untrusted.example/private-value"}`}}, 1, []string{`"code":"FORBIDDEN"`, `"status":403`}},
		{"unsupported", "env " + liveEnv, map[string]commandFixture{inspectPath: {404, "private-value"}}, 1, []string{`"code":"PORTAL_ERROR"`}},
		{"bad target", "env dev other", nil, 2, []string{`"code":"INVALID_ARGUMENT"`}},
		{"missing value", "env --project-uuid", nil, 2, []string{`"code":"INVALID_ARGUMENT"`}},
		{"invalid color", "env --color=invalid", nil, 2, []string{`"code":"INVALID_ARGUMENT"`}},
		{"conflicting UUIDs", "env --project-uuid " + liveProject + " --project-uuid " + liveEnv, nil, 2, []string{`"code":"INVALID_ARGUMENT"`}},
		{"conflicting paths", "env --project first -p second", nil, 2, []string{`"code":"INVALID_ARGUMENT"`}},
		{"unknown flag", "env --bad-option", nil, 2, []string{`"code":"INVALID_ARGUMENT"`}},
		{"conflicting flags", "env dev --available", nil, 2, []string{`"code":"INVALID_ARGUMENT"`}},
		{"no checkout", "env", nil, 2, []string{`"code":"INVALID_ARGUMENT"`}},
		{"signed out", "env " + liveEnv, nil, 1, []string{`"code":"UNAUTHORIZED"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := runEnvironmentCommand(t, tc.args+" --format=json", tc.replies, tc.exit, tc.name == "signed out")
			var buf bytes.Buffer
			if err := json.Compact(&buf, []byte(raw)); err != nil {
				t.Fatalf("expected one JSON document: %v: %s", err, raw)
			}
			for _, want := range tc.want {
				if !strings.Contains(buf.String(), want) {
					t.Errorf("missing %s in %s", want, raw)
				}
			}
			if strings.Contains(raw, "private-value") || (tc.exit != 0 && !strings.Contains(raw, `"nextStep"`)) {
				t.Errorf("unsafe or incomplete output: %s", raw)
			}
		})
	}
}

func TestEnvironmentProjectAuth(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "metaplay-project.yaml")
	config := []byte("projectID: blue-game\nenvironments:\n  - humanId: blue-game-dev\n    stackDomain: Test.Example.\n    aliases: [dev]\n    authProvider: corp\n")
	if err := os.WriteFile(path, config, 0600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"dev", liveEnv} {
		replies := map[string]commandFixture{inspectPath: {200, liveRow}}
		if target == "dev" {
			replies[statusPath] = commandFixture{200, liveOverview}
		}
		output := runEnvironmentCommand(t, "env "+target+" -p "+dir+" --project-uuid "+liveProject+" --details --format=json", replies, 0, false)
		if !json.Valid([]byte(output)) || !strings.Contains(output, "project_auth_required") {
			t.Fatal(output)
		}
	}
	runEnvironmentCommand(t, "env -p "+dir+" --project-id other-game --format=json", nil, 2, false)
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, config) {
		t.Fatalf("checkout changed: %v", err)
	}
}

func TestLegacyEnvironmentInfo(t *testing.T) {
	lookup := `{"environments":[` + strings.TrimSuffix(liveRow, "}") + `,"createdAt":"2026-03-01","url":"","envDomain":""}]}`
	replies := map[string]commandFixture{
		"/api/cli/v1/environments?environmentId=blue-game-dev":                          {200, lookup},
		"/api/cli/v1/environments?environmentId=blue-game-dev&stackDomain=test.example": {200, lookup},
		discoveryPath: {404, ""}, stackPath: {200, stackDetails},
		"/v0/credentials/blue-game-dev/k8s": {403, `{"error":"unavailable"}`},
	}
	for _, name := range []string{"env-info", "environment-info"} {
		t.Run(name, func(t *testing.T) {
			output := runEnvironmentCommand(t, name+" blue-game-dev --format=json", replies, 0, false)
			var got map[string]json.RawMessage
			if json.Unmarshal([]byte(output), &got) != nil || len(got) != 5 || string(got["format"]) != `"legacy"` || !bytes.Contains(got["deployment"], []byte(`"server_hostname"`)) || !bytes.Contains(got["observability"], []byte(`"loki_endpoint"`)) {
				t.Fatalf("unexpected legacy shape: %s", output)
			}
			// The JSON output is the stack's whole record, including what scripts read
			// to reach the environment's private bucket and observability.
			for _, field := range []string{`"s3_bucket_private": "private-bucket"`, `"client_secret": "private-value"`, `"loki_password": "private-value"`, `"prometheus_password": "private-value"`} {
				if !strings.Contains(output, field) {
					t.Errorf("missing %s in %s", field, output)
				}
			}
		})
	}

	// A stack serving the v1 route prints exactly what the legacy route did.
	legacy := runEnvironmentCommand(t, "environment-info blue-game-dev --format=json", replies, 0, false)
	delete(replies, stackPath)
	replies[discoveryPath] = commandFixture{200, `{"capabilities":{"tenantDeployment":["v1"]}}`}
	replies["/tenant/v1/blue-game-dev/deployment"] = commandFixture{200, v1StackDetails}
	if current := runEnvironmentCommand(t, "environment-info blue-game-dev --format=json", replies, 0, false); current != legacy {
		t.Fatalf("output differs across versions:\n%s\nvs\n%s", current, legacy)
	}

	text := runEnvironmentCommand(t, "environment-info blue-game-dev", replies, 0, false)
	for _, heading := range []string{"Portal information:", "Environment details:", "Observability:", "OAuth2 client:", "Database:"} {
		if !strings.Contains(text, heading) {
			t.Errorf("missing %s in %s", heading, text)
		}
	}
}
