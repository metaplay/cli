/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/hashicorp/go-version"

	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
)

func updateEnvironmentsInYAML(t *testing.T, input string, envs []portalapi.EnvironmentInfo) (string, error) {
	t.Helper()
	project := &metaproj.MetaplayProject{RelativeDir: t.TempDir()}
	path := filepath.Join(project.RelativeDir, metaproj.ConfigFileName)
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := (&updateProjectEnvironmentsOpts{}).mergeProjectConfigEnvironments(project, envs)
	if err != nil || file == nil {
		return input, err
	}
	return string(file.content), nil
}

func TestUpdateEnvironments(t *testing.T) {
	singleEnv := []portalapi.EnvironmentInfo{
		{
			Name:        "Development",
			HumanID:     "lovely-wombats-build-nimbly",
			Type:        portalapi.EnvironmentTypeDevelopment,
			StackDomain: "dev.metaplay.io",
			HostingType: portalapi.HostingTypeMetaplayHosted,
		},
	}

	twoEnvs := []portalapi.EnvironmentInfo{
		{
			Name:        "Development",
			HumanID:     "tough-falcons",
			Type:        portalapi.EnvironmentTypeDevelopment,
			StackDomain: "dev.metaplay.io",
			HostingType: portalapi.HostingTypeMetaplayHosted,
		},
		{
			Name:        "Production",
			HumanID:     "happy-pandas",
			Type:        portalapi.EnvironmentTypeProduction,
			StackDomain: "prod.metaplay.io",
			HostingType: portalapi.HostingTypeMetaplayHosted,
		},
	}

	tests := []struct {
		name     string
		input    string
		envs     []portalapi.EnvironmentInfo
		expected string
	}{
		{
			name: "null environments with no new envs stays null",
			input: `# Test config
projectID: test-project
environments:
`,
			envs: []portalapi.EnvironmentInfo{},
			expected: `# Test config
projectID: test-project
environments:
`,
		},
		{
			name: "null environments with new env produces block-style with correct indentation",
			input: `# Test config
projectID: test-project
environments:
`,
			envs: singleEnv,
			expected: `# Test config
projectID: test-project
environments:
  - name: Development
    hostingType: metaplay-hosted
    humanId: lovely-wombats-build-nimbly
    type: development
    stackDomain: dev.metaplay.io
`,
		},
		{
			name: "empty list with new env produces block-style with correct indentation",
			input: `# Test config
projectID: test-project
environments: []
`,
			envs: singleEnv,
			expected: `# Test config
projectID: test-project
environments:
  - name: Development
    hostingType: metaplay-hosted
    humanId: lovely-wombats-build-nimbly
    type: development
    stackDomain: dev.metaplay.io
`,
		},
		{
			name: "empty list with multiple envs produces block-style",
			input: `# Test config
projectID: test-project
environments: []
`,
			envs: twoEnvs,
			expected: `# Test config
projectID: test-project
environments:
  - name: Development
    hostingType: metaplay-hosted
    humanId: tough-falcons
    type: development
    stackDomain: dev.metaplay.io
  - name: Production
    hostingType: metaplay-hosted
    humanId: happy-pandas
    type: production
    stackDomain: prod.metaplay.io
`,
		},
		{
			name: "null environments with multiple envs produces block-style",
			input: `# Test config
projectID: test-project
environments:
`,
			envs: twoEnvs,
			expected: `# Test config
projectID: test-project
environments:
  - name: Development
    hostingType: metaplay-hosted
    humanId: tough-falcons
    type: development
    stackDomain: dev.metaplay.io
  - name: Production
    hostingType: metaplay-hosted
    humanId: happy-pandas
    type: production
    stackDomain: prod.metaplay.io
`,
		},
		{
			name: "preserves other fields in the file",
			input: `# Test config
projectID: test-project
buildRootDir: .
sdkRootDir: MetaplaySDK
environments: []
`,
			envs: singleEnv,
			expected: `# Test config
projectID: test-project
buildRootDir: .
sdkRootDir: MetaplaySDK
environments:
  - name: Development
    hostingType: metaplay-hosted
    humanId: lovely-wombats-build-nimbly
    type: development
    stackDomain: dev.metaplay.io
`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := updateEnvironmentsInYAML(t, tc.input, tc.envs)
			if err != nil {
				t.Fatalf("updateEnvironmentsInYAML failed: %v", err)
			}

			if result != tc.expected {
				t.Errorf("Output mismatch.\nExpected:\n%s\nGot:\n%s", tc.expected, result)
			}
		})
	}
}

func TestSyncProjectEnvironments(t *testing.T) {
	const input = `# Local project
projectID: blue-game
environments:
  - name: Hidden
    humanId: blue-game-dev
    stackDomain: hidden.example.com
    type: development
    aliases: [hidden]
  - name: Old # retain name comment
    humanId: blue-game-dev
    type: staging
    stackDomain: A.Example.com. # retain stack
    aliases: [mine] # retain alias
    serverValuesFile: server.yaml
    botclientValuesFile: bot.yaml
    authProvider: custom
  - name: Local
    humanId: local-only
    type: development
    stackDomain: local.example.com
`
	const env = `{"environmentId":"blue-game-dev","name":"Updated","environmentType":"development","stackDomain":"a.example.com","hostingType":"self-hosted"}`
	equivalent := strings.Replace(env, "a.example.com", "A.Example.com.", 1)
	other := strings.Replace(env, "a.example.com", "b.example.com", 1)
	for _, tc := range []struct {
		name, body string
		status     int
		wantErr    bool
	}{
		{"restricted", `{"environments":[` + env + "," + other + `]}`, 200, false},
		{"empty", `{"environments":[]}`, 200, false},
		{"duplicate", `{"environments":[` + env + "," + env + `]}`, 200, true},
		{"equivalent stacks", `{"environments":[` + env + "," + equivalent + `]}`, 200, true},
		{"invisible", `{"code":"PROJECT_NOT_FOUND","message":"hidden"}`, 404, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "GET" || r.RequestURI != "/api/cli/v1/projects/blue-game/environments" {
					t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			previous := common.PortalBaseURL
			common.PortalBaseURL = server.URL
			defer func() { common.PortalBaseURL = previous }()
			project := &metaproj.MetaplayProject{RelativeDir: t.TempDir(), Config: metaproj.ProjectConfig{ProjectHumanID: "blue-game"}}
			path := filepath.Join(project.RelativeDir, metaproj.ConfigFileName)
			if err := os.WriteFile(path, []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			o := &updateProjectEnvironmentsOpts{}
			planned, err := o.planFiles(project, portalapi.NewClient(&auth.TokenSet{AccessToken: "test-token"}))
			if err == nil {
				err = o.writePlannedFiles(context.Background(), planned)
			}
			if (err != nil) != tc.wantErr || calls.Load() != 1 {
				t.Fatalf("calls=%d, error=%v", calls.Load(), err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name != "restricted" {
				if string(got) != input {
					t.Errorf("unexpected write:\n%s", got)
				}
				return
			}
			for _, comment := range []string{"# Local project", "# retain name comment", "# retain alias", "# retain stack"} {
				if !strings.Contains(string(got), comment) {
					t.Errorf("missing %s:\n%s", comment, got)
				}
			}
			var config metaproj.ProjectConfig
			if err := yaml.Unmarshal(got, &config); err != nil || len(config.Environments) != 4 {
				t.Fatalf("invalid result %v:\n%s", err, got)
			}
			hidden, updated, local, added := config.Environments[0], config.Environments[1], config.Environments[2], config.Environments[3]
			if hidden.Name != "Hidden" || hidden.StackDomain != "hidden.example.com" || local.Name != "Local" || added.StackDomain != "b.example.com" || len(added.Aliases) != 0 || updated.Name != "Updated" || updated.Type != "development" || updated.HostingType != "self-hosted" || updated.ServerValuesFile != "server.yaml" || updated.BotClientValuesFile != "bot.yaml" || updated.AuthProvider != "custom" || strings.Join(updated.Aliases, ",") != "mine" {
				t.Fatalf("bad merge:\n%s", got)
			}
			if _, err := config.FindEnvironmentConfig("blue-game-dev"); err == nil {
				t.Error("resolved ambiguous ID")
			}
			if e, err := config.FindEnvironmentConfig("mine"); err != nil || e.StackDomain != "a.example.com" {
				t.Errorf("wrong target %+v %v", e, err)
			}
		})
	}
}

func TestSyncUnresolvedLocalStack(t *testing.T) {
	for _, input := range []string{
		`environments:
  - name: Unresolved
    humanId: blue-game-dev
    type: development
`,
		`environments:
  - name: One
    type: development
    humanId: blue-game-dev
    stackDomain: a.example.com
  - name: Two
    humanId: blue-game-dev
    type: development
    stackDomain: A.Example.com.
`,
	} {
		got, err := updateEnvironmentsInYAML(t, input, []portalapi.EnvironmentInfo{{Name: "Visible", HumanID: "blue-game-dev", StackDomain: "a.example.com", Type: "production", HostingType: "self-hosted"}})
		if err == nil || got != input {
			t.Errorf("expected no changes and error, got %v and %s", err, got)
		}
	}
}

func TestSyncRejectsInvalidMergedEnvironments(t *testing.T) {
	const input = `projectID: blue-game
environments:
  - name: Hidden
    humanId: blue-game-dev
    stackDomain: hidden.example.com
    type: development
    aliases: [preview]
  - name: Visible
    humanId: blue-game-dev
    stackDomain: visible.example.com
    type: development
`
	for _, tc := range []struct{ name, id, display, reason string }{
		{"rename conflicts with hidden alias", "blue-game-dev", "preview", "conflicts with name"},
		{"new ID conflicts with hidden alias", "preview", "New", "conflicts with humanId"},
		{"new suffix conflicts with hidden alias", "blue-game-preview", "New", "Multiple environments match 'preview'"},
		{"invalid ID", "invalid id", "New", "invalid 'humanId'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := updateEnvironmentsInYAML(t, input, []portalapi.EnvironmentInfo{{Name: tc.display, HumanID: tc.id, StackDomain: "visible.example.com", Type: "development", HostingType: "self-hosted"}})
			if err == nil || !strings.Contains(err.Error(), tc.reason) || got != input {
				t.Fatalf("expected unchanged file and %q, got %v and %s", tc.reason, err, got)
			}
		})
	}
}

func TestSyncAllowsAliasMatchingOwnSuffix(t *testing.T) {
	const input = `projectID: blue-game
environments:
  - name: Old
    humanId: blue-game-preview
    stackDomain: visible.example.com
    type: development
    aliases: [preview]
`
	got, err := updateEnvironmentsInYAML(t, input, []portalapi.EnvironmentInfo{{Name: "New", HumanID: "blue-game-preview", StackDomain: "visible.example.com", Type: "development", HostingType: "self-hosted"}})
	if err != nil || !strings.Contains(got, "name: New") || !strings.Contains(got, "aliases: [preview]") {
		t.Fatalf("expected updated environment with alias, got %v and %s", err, got)
	}
}

// Running 'update project-environments' right after 'init project-config' must
// leave the file byte-identical: same fields and same whitespace.
func TestUpdateAfterInitLeavesFileUnchanged(t *testing.T) {
	envs := []portalapi.EnvironmentInfo{
		{Name: "Development", HumanID: "lovely-wombats-build-nimbly", Type: portalapi.EnvironmentTypeDevelopment, StackDomain: "p1.metaplay.io", HostingType: portalapi.HostingTypeMetaplayHosted},
		{Name: "Production", HumanID: "blue-game-prod", Type: portalapi.EnvironmentTypeProduction, StackDomain: "games.example.com", HostingType: portalapi.HostingTypeSelfHosted},
	}
	chartVersion := version.Must(version.NewVersion("1.0.0"))
	sdkMetadata := &metaproj.MetaplayVersionMetadata{
		DefaultDotnetRuntimeVersion:  "8.0",
		DefaultServerChartVersion:    chartVersion,
		DefaultBotClientChartVersion: chartVersion,
	}
	initYAML, _, err := metaproj.RenderProjectConfigYAML(sdkMetadata, "Unity", "MetaplaySDK", "Shared", "Backend", &portalapi.ProjectInfo{HumanID: "blue-game"}, envs)
	if err != nil {
		t.Fatal(err)
	}
	got, err := updateEnvironmentsInYAML(t, initYAML, envs)
	if err != nil {
		t.Fatal(err)
	}
	if got != initYAML {
		t.Fatalf("update changed the file written by init.\n--- init:\n%s\n--- after update:\n%s", initYAML, got)
	}
}
