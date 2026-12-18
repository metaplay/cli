/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
)

func portalEnvironments(t *testing.T, raw string) *portalapi.ListProjectClientConfigsResponse {
	t.Helper()
	var response portalapi.ListProjectClientConfigsResponse
	if err := json.Unmarshal([]byte(raw), &response); err != nil {
		t.Fatal(err)
	}
	return &response
}

const completeClientConfig = `{
	"serverHost": "lovely-wombats.p1.example", "serverPorts": [9339], "webSocketPorts": [9380], "tls": true,
	"cdnBaseUrl": "https://lovely-wombats-assets.p1.example/", "publicWebApiUrl": "https://lovely-wombats-public.p1.example/",
	"adminApiBaseUrl": "https://lovely-wombats-admin.p1.example/api/",
	"oauth2": {"clientId": "id", "clientSecret": "secret", "audience": "aud", "authorizationEndpoint": "https://auth.example/oauth2/auth",
		"tokenEndpoint": "https://auth.example/oauth2/token", "localCallback": "http://localhost:42543/oauth2/", "useStateParameter": true}
}`

// An environment the caller cannot read, or one whose config is incomplete, must never be written: its entry keeps
// what it held, and no entry is removed.
func TestEnvironmentsFromPortal_SetsAsideIncompleteEnvironments(t *testing.T) {
	response := portalEnvironments(t, `{"environments": [
		{"environmentId": "lovely-wombats", "name": "Dev", "environmentType": "development", "clientConfig": `+completeClientConfig+`},
		{"environmentId": "no-role", "name": "Prod", "environmentType": "production", "unavailableReason": "You have no role on this environment"},
		{"environmentId": "no-oauth", "name": "Stage", "environmentType": "staging", "clientConfig": {
			"serverHost": "h", "serverPorts": [9339], "webSocketPorts": [9380], "tls": true,
			"cdnBaseUrl": "c", "publicWebApiUrl": "p", "adminApiBaseUrl": "a"}},
		{"environmentId": "no-ports", "name": "Test", "environmentType": "development", "clientConfig": `+
		strings.Replace(completeClientConfig, `"serverPorts": [9339]`, `"serverPorts": []`, 1)+`}
	]}`)

	environments, unavailable := environmentsFromPortal(response)

	if len(environments) != 1 || environments[0].HumanID != "lovely-wombats" || environments[0].OAuth2.ClientSecret != "secret" {
		t.Fatalf("environments = %+v", environments)
	}
	var ids []string
	for _, skip := range unavailable {
		ids = append(ids, skip.humanID)
		if skip.reason == "" {
			t.Errorf("%s: no reason given", skip.humanID)
		}
	}
	if strings.Join(ids, ",") != "no-role,no-oauth,no-ports" {
		t.Fatalf("unavailable = %v", ids)
	}
}

func TestWriteEnvironmentConfigs_LeavesUnreadableEntriesAlone(t *testing.T) {
	original := "[\n  {\n    \"Version\": 2,\n    \"Id\": \"no-role\",\n    \"DisplayName\": \"Mine\"\n  }\n]"
	path := filepath.Join(t.TempDir(), "EnvironmentConfigs.json")
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	response := portalEnvironments(t, `{"environments": [
		{"environmentId": "no-role", "name": "Prod", "environmentType": "production", "unavailableReason": "You have no role on this environment"}
	]}`)

	if err := (&updateEnvironmentConfigsOpts{}).writeEnvironmentConfigs(context.Background(), path, []byte(original), response); err != nil {
		t.Fatal(err)
	}
	written, _ := os.ReadFile(path)
	if string(written) != original {
		t.Fatalf("file changed:\n%s", written)
	}
}

func TestWriteEnvironmentConfigs_DryRunWritesNothing(t *testing.T) {
	original := "[]"
	path := filepath.Join(t.TempDir(), "EnvironmentConfigs.json")
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	response := portalEnvironments(t, `{"environments": [
		{"environmentId": "lovely-wombats", "name": "Dev", "environmentType": "development", "clientConfig": `+completeClientConfig+`}
	]}`)

	if err := (&updateEnvironmentConfigsOpts{flagDryRun: true}).writeEnvironmentConfigs(context.Background(), path, []byte(original), response); err != nil {
		t.Fatal(err)
	}
	if written, _ := os.ReadFile(path); string(written) != original {
		t.Fatalf("dry run wrote the file:\n%s", written)
	}

	if err := (&updateEnvironmentConfigsOpts{}).writeEnvironmentConfigs(context.Background(), path, []byte(original), response); err != nil {
		t.Fatal(err)
	}
	written, _ := os.ReadFile(path)
	if !strings.Contains(string(written), `"Id": "lovely-wombats"`) {
		t.Fatalf("entry not added:\n%s", written)
	}
	// Windows has no Unix permission bits: Go reports every writable file as 0666.
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v", info.Mode().Perm())
	}
}

func makeUnityProject(t *testing.T, dir string, withConfigs bool) {
	t.Helper()
	for _, sub := range []string{"Assets", "ProjectSettings/Metaplay", "Packages"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "Packages", "manifest.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if withConfigs {
		if err := os.WriteFile(filepath.Join(dir, "ProjectSettings", "Metaplay", "EnvironmentConfigs.json"), []byte("[]"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResolveUnityProject(t *testing.T) {
	root := t.TempDir()
	project := &metaproj.MetaplayProject{RelativeDir: root, Config: metaproj.ProjectConfig{SdkRootDir: "MetaplaySDK"}}
	makeUnityProject(t, filepath.Join(root, "MetaplaySDK", "Samples", "Idler"), true) // The SDK's own sample.
	makeUnityProject(t, filepath.Join(root, "Tools", "Viewer"), false)                // No environment configs.
	makeUnityProject(t, filepath.Join(root, "Game"), true)

	dir, err := (&updateEnvironmentConfigsOpts{}).resolveUnityProject(project)
	if err != nil || dir != filepath.Join(root, "Game") {
		t.Fatalf("dir = %q, err = %v", dir, err)
	}

	makeUnityProject(t, filepath.Join(root, "Other"), true)
	if _, err := (&updateEnvironmentConfigsOpts{}).resolveUnityProject(project); err == nil {
		t.Fatal("expected an error with two Unity projects")
	}
	dir, err = (&updateEnvironmentConfigsOpts{flagUnityProject: "Other"}).resolveUnityProject(project)
	if err != nil || dir != filepath.Join(root, "Other") {
		t.Fatalf("dir = %q, err = %v", dir, err)
	}
	if _, err := (&updateEnvironmentConfigsOpts{flagUnityProject: "../outside"}).resolveUnityProject(project); err == nil {
		t.Fatal("expected an error for a path outside the project")
	}
}
