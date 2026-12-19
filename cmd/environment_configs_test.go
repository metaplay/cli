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
		{"environmentId": "lovely-wombats", "stackDomain": "p1.example", "name": "Dev", "environmentType": "development", "clientConfig": `+completeClientConfig+`},
		{"environmentId": "no-role", "stackDomain": "p1.example", "name": "Prod", "environmentType": "production", "unavailable": {"kind": "no_role", "reason": "You have no role on this environment"}},
		{"environmentId": "no-secret", "stackDomain": "p1.example", "name": "Stage", "environmentType": "staging", "clientConfig": `+
		strings.Replace(completeClientConfig, `"clientSecret": "secret"`, `"clientSecret": ""`, 1)+`},
		{"environmentId": "no-ports", "stackDomain": "p1.example", "name": "Test", "environmentType": "development", "clientConfig": `+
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

func TestPlanEnvironmentConfigFiles_LeavesUnreadableEntriesAlone(t *testing.T) {
	original := "[\n  {\n    \"Version\": 2,\n    \"Id\": \"no-role\",\n    \"DisplayName\": \"Mine\"\n  }\n]"
	path := filepath.Join(t.TempDir(), "EnvironmentConfigs.json")
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	response := portalEnvironments(t, `{"environments": [
		{"environmentId": "no-role", "stackDomain": "p1.example", "name": "Prod", "environmentType": "production", "unavailable": {"kind": "no_role", "reason": "You have no role on this environment"}}
	]}`)

	planned, err := planEnvironmentConfigFiles([]environmentConfigsFile{{path, []byte(original)}}, response, currentFormat)
	if err != nil {
		t.Fatal(err)
	}
	if len(planned) != 1 || string(planned[0].content) != original {
		t.Fatalf("file would change:\n%s", planned[0].content)
	}
}

// One environment ID on two stacks cannot be told apart in the file, where the ID is the entry's key.
func TestEnvironmentsFromPortal_SetsAsideAnIDOnTwoStacks(t *testing.T) {
	response := portalEnvironments(t, `{"environments": [
		{"environmentId": "lovely-wombats", "stackDomain": "p1.example", "name": "Dev", "environmentType": "development", "clientConfig": `+completeClientConfig+`},
		{"environmentId": "lovely-wombats", "stackDomain": "p2.example", "name": "Dev", "environmentType": "development", "clientConfig": `+completeClientConfig+`},
		{"environmentId": "tough-falcons", "stackDomain": "p1.example", "name": "Prod", "environmentType": "production", "clientConfig": `+completeClientConfig+`}
	]}`)

	environments, unavailable := environmentsFromPortal(response)

	if len(environments) != 1 || environments[0].HumanID != "tough-falcons" {
		t.Fatalf("environments = %+v", environments)
	}
	if len(unavailable) != 2 || !strings.Contains(unavailable[0].reason, "p1.example") || !strings.Contains(unavailable[1].reason, "p2.example") {
		t.Fatalf("unavailable = %+v", unavailable)
	}
}

// Nothing is written until every file is computed, and a dry run writes nothing at all.
func TestWritePlannedFiles(t *testing.T) {
	dir := t.TempDir()
	changed, same := filepath.Join(dir, "changed.json"), filepath.Join(dir, "same.json")
	for _, path := range []string{changed, same} {
		if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	planned := []plannedFile{{path: changed, content: []byte("new")}, {path: same, content: []byte("old")}}
	read := func(path string) string {
		t.Helper()
		contents, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(contents)
	}

	if err := (&updateProjectEnvironmentsOpts{flagDryRun: true}).writePlannedFiles(context.Background(), planned); err != nil {
		t.Fatal(err)
	}
	if read(changed) != "old" {
		t.Fatal("dry run wrote a file")
	}

	if err := (&updateProjectEnvironmentsOpts{}).writePlannedFiles(context.Background(), planned); err != nil {
		t.Fatal(err)
	}
	if read(changed) != "new" || read(same) != "old" {
		t.Fatalf("changed = %q, same = %q", read(changed), read(same))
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

// readEnvironmentConfigFiles reads the environment configs of every client project the command would update.
func readEnvironmentConfigFiles(project *metaproj.MetaplayProject) ([]environmentConfigsFile, error) {
	clientProjects, err := findClientProjectsWithEnvironmentConfigs(project)
	if err != nil {
		return nil, err
	}
	var files []environmentConfigsFile
	for _, dir := range clientProjects {
		file, err := readUnityEnvironmentConfigs(dir)
		if err != nil {
			return nil, err
		}
		if file != nil {
			files = append(files, *file)
		}
	}
	return files, nil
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

// A project whose SDK is too old for the command, or whose SDK version cannot be read, has its environment
// configs left alone without their contents being read, so the rest of the command still runs.
func TestPlanEnvironmentConfigs_LeavesFilesAloneWithoutASupportedSDK(t *testing.T) {
	for _, sdkVersion := range []string{"31.0.0", ""} {
		root := t.TempDir()
		project := &metaproj.MetaplayProject{RelativeDir: root, Config: metaproj.ProjectConfig{SdkRootDir: "MetaplaySDK"}}
		makeUnityProject(t, filepath.Join(root, "Game"), true)
		writeTestFile(t, filepath.Join(root, "Game", environmentconfigs.UnityFilePath), "not json")
		if sdkVersion != "" {
			writeTestFile(t, filepath.Join(root, "MetaplaySDK", "version.yaml"), "sdkVersion: "+sdkVersion+"\n")
		}
		planned, err := planEnvironmentConfigs(project, nil)
		if err != nil || len(planned) != 0 {
			t.Fatalf("SDK %q: planned = %v, error = %v", sdkVersion, planned, err)
		}
	}
}

func TestFindUnityProjectPaths_StopsAtTheDepthLimit(t *testing.T) {
	root := t.TempDir()
	atLimit := filepath.Join("a", "b", "c", "d", "Game")
	beyondLimit := filepath.Join("a", "b", "c", "d", "e", "Game")
	makeUnityProject(t, filepath.Join(root, atLimit), true)
	makeUnityProject(t, filepath.Join(root, beyondLimit), true)

	found, err := findUnityProjectPaths(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0] != atLimit {
		t.Fatalf("expected only %s, got %v", atLimit, found)
	}
}
