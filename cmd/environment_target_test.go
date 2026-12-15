/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
)

func TestResolveLiveEnvironment(t *testing.T) {
	const (
		project   = "84e45d1c-7396-45f1-b635-92e260398578"
		first     = "0708af15-f8dc-48b0-bab0-6379e12f7630"
		second    = "0547be16-fa58-42e6-852d-b31bbab2c9dc"
		discovery = "/api/cli/v1/projects"
		overview  = discovery + "/" + project + "/environment-status"
		lookup    = "/api/cli/v1/environments?environmentId=shared"
		detail    = "/api/cli/v1/environments/" + first
		config    = `projectID: test-project
environments:
  - humanId: shared
    stackDomain: a.example
    aliases: [alpha]
  - humanId: shared
    stackDomain: missing.example
    aliases: [Beta]
`
	)
	row := func(id, name, stack string) string {
		return fmt.Sprintf(`{"environmentUuid":"%s","projectUuid":"%s","projectId":"test-project","environmentId":"shared","stackDomain":"%s","name":"%s",
 "url":"","envDomain":"","createdAt":"2026-03-01","portalUrl":"https://example.com","environmentType":"development","hostingType":"self-hosted","lifecycle":"active",
 "infrastructure":{"status":"ready"},"deployment":{"status":"unknown"},"actions":{"editEnvironment":{"available":false},"manageMembers":{"available":false},"manageDeployment":{"available":false}}}`, id, project, stack, name)
	}
	a, b := row(first, "One", "a.example"), row(second, "Beta", "b.example")
	both := a + "," + b
	oldURL, oldPath, interactive := common.PortalBaseURL, flagProjectConfigPath, tui.IsInteractiveMode()
	t.Cleanup(func() {
		common.PortalBaseURL, flagProjectConfigPath = oldURL, oldPath
		tui.SetInteractiveMode(interactive)
	})
	tui.SetInteractiveMode(false)
	dir := t.TempDir()
	file := filepath.Join(dir, metaproj.ConfigFileName)
	if err := os.WriteFile(file, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		name             string
		uuid, id, target string
		path, cwd        bool
		rows, response   string
		want             []string
		code             string
	}{
		{name: "UUID skips checkout", cwd: true, target: first, want: []string{detail}},
		{name: "project UUID", uuid: project, want: []string{overview}},
		{name: "project ID", id: "test-project", want: []string{discovery, overview}},
		{name: "explicit directory", path: true, want: []string{discovery, overview}},
		{name: "checkout alias", cwd: true, target: "alpha", want: []string{discovery, overview, detail}},
		{name: "alias with explicit UUID", uuid: project, cwd: true, target: "alpha", want: []string{overview, detail}},
		{name: "alias with explicit ID", id: "test-project", cwd: true, target: "alpha", want: []string{discovery, overview, detail}},
		{name: "live name", uuid: project, target: "One", want: []string{overview, detail}},
		{name: "live name in another letter case", uuid: project, target: "oNE", want: []string{overview, detail}},
		{name: "alias cannot fall through to name", path: true, target: "Beta", code: "stale_alias", want: []string{discovery, overview}},
		{name: "human ID across stacks", uuid: project, target: "shared", code: "ambiguous_environment", want: []string{overview}},
		{name: "no checkout ambiguity", target: "shared", code: "ambiguous_environment", want: []string{lookup}},
		{name: "no checkout human ID", target: "shared", rows: a, want: []string{lookup, detail}},
		{name: "stack changed before inspection", target: "One", uuid: project, response: row(first, "One", "moved.example"), want: []string{overview, detail}, code: "environment_changed"},
		{name: "detail lacks human project ID", target: first, id: "test-project", response: strings.Replace(a, `"projectId":"test-project",`, "", 1), want: []string{detail, overview}},
		{name: "unknown target", target: "missing", uuid: project, code: "environment_not_found", want: []string{overview}},
		{name: "missing selector", code: "usage"},
		// A display name cannot be looked up without a project. An ID can, in any letter case.
		{name: "name without a project", target: "QA East", code: "usage"},
		{name: "no checkout human ID in capitals", target: "SHARED", rows: a, want: []string{lookup, detail}},
		{name: "bad project UUID", uuid: "broken", code: "usage"},
		{name: "directory mismatch", path: true, id: "other-project", code: "usage"},
		// A mismatch that only the portal reply reveals is a runtime failure, with no usage text.
		{name: "project UUID mismatch", uuid: project, id: "other-project", code: "project_mismatch", want: []string{overview}},
		{name: "environment mismatch", uuid: second, target: first, code: "project_mismatch", want: []string{detail}},
		{name: "same project", uuid: project, id: "test-project", path: true, target: first, want: []string{detail}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flagProjectConfigPath = ""
			if tc.path {
				flagProjectConfigPath = dir
			}
			if tc.cwd {
				t.Chdir(dir)
			}
			rows := tc.rows
			if rows == "" {
				rows = both
			}
			var got []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = append(got, r.URL.RequestURI())
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.RequestURI() {
				case discovery:
					_, _ = fmt.Fprintf(w, `{"organizations":[{"name":"Studio","role":"member","projects":[{"projectId":"test-project","projectUuid":"%s","name":"Game","tier":"free"}]}]}`, project)
				case overview:
					_, _ = fmt.Fprintf(w, `{"projectUuid":"%s","projectId":"test-project","portalUrl":"https://example.com","createEnvironment":{"available":false},"creationOptions":[],"environments":[%s]}`, project, rows)
				case lookup:
					_, _ = fmt.Fprintf(w, `{"environments":[%s]}`, rows)
				case detail:
					if tc.response != "" {
						_, _ = fmt.Fprint(w, tc.response)
					} else {
						_, _ = fmt.Fprint(w, a)
					}
				default:
					http.NotFound(w, r)
				}
			}))
			common.PortalBaseURL = server.URL
			client := portalapi.NewClient(&auth.TokenSet{AccessToken: "test"})
			live, err := resolveLiveTarget(t.Context(), client, tc.uuid, tc.id, tc.target)
			server.Close()
			if !slices.Equal(got, tc.want) {
				t.Errorf("requests = %v, want %v", got, tc.want)
			}
			switch tc.code {
			case "":
				if err != nil {
					t.Fatal(err)
				}
				list, env := live.Project, live.Environment
				if tc.target == "" {
					if list == nil || list.ProjectUuid.String() != project || env != nil {
						t.Fatal("expected project overview")
					}
				} else if env == nil || env.EnvironmentUuid.String() != first || list != nil {
					t.Fatal("expected first environment")
				}
			case "usage":
				if !clierrors.IsUsageError(err) {
					t.Fatalf("expected usage error, got %v", err)
				}
			default:
				choices := []string{first, second}
				if tc.code == "environment_changed" || tc.code == "project_mismatch" {
					choices = nil
				}
				var selection *environmentSelectionError
				if !errors.As(err, &selection) || selection.Code != tc.code || !slices.Equal(selection.Choices, choices) || strings.Contains(selection.Message, ".example") {
					t.Fatalf("unexpected selection error %#v", err)
				}
				// People get a name and an ID for each choice, and the project that was searched.
				if tc.code == "environment_not_found" && tc.uuid != "" && (len(selection.Labels) != 2 || !strings.Contains(selection.Labels[0], "One (") || !strings.Contains(selection.Message, "test-project")) {
					t.Fatalf("unhelpful selection error %#v", selection)
				}
			}
			if data, err := os.ReadFile(file); err != nil || string(data) != config {
				t.Fatal("local project file changed")
			}
		})
	}
}

// A project file that cannot be read is a local problem, not a failed portal request.
func TestUnreadableEnvironmentCheckout(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, metaproj.ConfigFileName), 0700); err != nil {
		t.Fatal(err)
	}
	previous := flagProjectConfigPath
	t.Cleanup(func() { flagProjectConfigPath = previous })
	flagProjectConfigPath = dir
	_, err := readEnvironmentCheckout()
	var selection *environmentSelectionError
	if !errors.As(err, &selection) || selection.Code != "project_file_unreadable" || selection.NextStep == "" {
		t.Fatalf("unexpected error %#v", err)
	}
}
