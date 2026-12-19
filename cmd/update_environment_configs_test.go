/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/metaplay/cli/pkg/environmentconfigs"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
)

var currentFormat, _ = environmentconfigs.FormatForSDK(40)

func portalEnvironments(t *testing.T, raw string) *portalapi.ListProjectClientConfigsResponse {
	t.Helper()
	var response portalapi.ListProjectClientConfigsResponse
	if err := json.Unmarshal([]byte(raw), &response); err != nil {
		t.Fatal(err)
	}
	return &response
}

const completeClientConfig = `{
	"connection": {"serverHost": "lovely-wombats.p1.example", "serverPorts": [9339], "webSocketPorts": [9380], "tls": true,
		"cdnBaseUrl": "https://lovely-wombats-assets.p1.example/", "publicWebApiUrl": "https://lovely-wombats-public.p1.example/"},
	"adminApi": {"baseUrl": "https://lovely-wombats-admin.p1.example/api/",
		"oauth2": {"clientId": "id", "clientSecret": "secret", "audience": "aud", "authorizationEndpoint": "https://auth.example/oauth2/auth",
			"tokenEndpoint": "https://auth.example/oauth2/token", "localCallback": "http://localhost:42543/oauth2/", "useStateParameter": true}}
}`

// An environment the caller cannot read, or one whose config is incomplete, must never be written: its entry keeps
// what it held, and no entry is removed.
func TestEnvironmentsFromPortal_SetsAsideIncompleteEnvironments(t *testing.T) {
	response := portalEnvironments(t, `{"environments": [
		{"environmentId": "lovely-wombats", "name": "Dev", "environmentType": "development", "clientConfig": `+completeClientConfig+`},
		{"environmentId": "no-role", "name": "Prod", "environmentType": "production", "unavailable": {"kind": "no_role", "reason": "You have no role on this environment"}},
		{"environmentId": "no-secret", "name": "Stage", "environmentType": "staging", "clientConfig": `+
		strings.Replace(completeClientConfig, `"clientSecret": "secret"`, `"clientSecret": ""`, 1)+`},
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
	if strings.Join(ids, ",") != "no-role,no-secret,no-ports" {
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
		{"environmentId": "no-role", "name": "Prod", "environmentType": "production", "unavailable": {"kind": "no_role", "reason": "You have no role on this environment"}}
	]}`)

	if err := (&updateEnvironmentConfigsOpts{}).updateFiles(context.Background(), []environmentConfigsFile{{path, []byte(original)}}, response, currentFormat); err != nil {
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

	if err := (&updateEnvironmentConfigsOpts{flagDryRun: true}).updateFiles(context.Background(), []environmentConfigsFile{{path, []byte(original)}}, response, currentFormat); err != nil {
		t.Fatal(err)
	}
	if written, _ := os.ReadFile(path); string(written) != original {
		t.Fatalf("dry run wrote the file:\n%s", written)
	}

	if err := (&updateEnvironmentConfigsOpts{}).updateFiles(context.Background(), []environmentConfigsFile{{path, []byte(original)}}, response, currentFormat); err != nil {
		t.Fatal(err)
	}
	written, _ := os.ReadFile(path)
	if !strings.Contains(string(written), `"Id": "lovely-wombats"`) {
		t.Fatalf("entry not added:\n%s", written)
	}
}

func makeUnityProject(t *testing.T, dir string, withConfigs bool) {
	t.Helper()
	for _, sub := range []string{"Assets", "ProjectSettings", "Packages"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "Packages", "manifest.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if withConfigs {
		writeTestFile(t, filepath.Join(dir, environmentconfigs.UnityFilePath), "[]")
	}
}

func writeTestFile(t *testing.T, path string, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadEnvironmentConfigFiles(t *testing.T) {
	root := t.TempDir()
	project := &metaproj.MetaplayProject{RelativeDir: root, Config: metaproj.ProjectConfig{SdkRootDir: "MetaplaySDK"}}
	paths := func() []string {
		t.Helper()
		files, err := readEnvironmentConfigFiles(project)
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, file := range files {
			paths = append(paths, file.path)
		}
		return paths
	}
	makeUnityProject(t, filepath.Join(root, "MetaplaySDK", "Samples", "Idler"), true) // The SDK's own sample.
	makeUnityProject(t, filepath.Join(root, "Tools", "Viewer"), false)                // No environment configs.

	// A game with no environment configs of its own has nothing to update, which is not an error.
	if found := paths(); len(found) != 0 {
		t.Fatalf("found = %v", found)
	}

	makeUnityProject(t, filepath.Join(root, "Game"), true)
	game := filepath.Join(root, "Game", environmentconfigs.UnityFilePath)
	if found := paths(); len(found) != 1 || found[0] != game {
		t.Fatalf("found = %v", found)
	}

	// A directory with a metaplay-project.yaml of its own is another Metaplay project, such as an SDK sample.
	makeUnityProject(t, filepath.Join(root, "Samples", "Idler"), true)
	writeTestFile(t, filepath.Join(root, "Samples", "Idler", metaproj.ConfigFileName), "")
	if found := paths(); len(found) != 1 || found[0] != game {
		t.Fatalf("found = %v", found)
	}

	// Every client project with environment configs is updated.
	makeUnityProject(t, filepath.Join(root, "Other"), true)
	if found := paths(); len(found) != 2 {
		t.Fatalf("found = %v", found)
	}

	writeTestFile(t, game, "not json")
	if _, err := readEnvironmentConfigFiles(project); err == nil {
		t.Fatal("expected an error for a file that is not JSON")
	}
	writeTestFile(t, game, "[]")
	writeTestFile(t, filepath.Join(root, "Other", environmentconfigs.UnityLegacyFilePath), "[]")
	if _, err := readEnvironmentConfigFiles(project); err == nil {
		t.Fatal("expected an error for environment configs in the old location")
	}
}
