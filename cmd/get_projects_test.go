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
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/zalando/go-keyring"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/portalapi"
)

func testOrgs() []portalapi.OrganizationWithProjects {
	return []portalapi.OrganizationWithProjects{
		{
			Name: "Zeta Studio",
			Role: "member",
			Projects: []portalapi.ProjectInfo{
				{HumanID: "tiny-brave-otter", Name: "Puzzle Proto", Type: portalapi.ProjectTierFree},
			},
		},
		{
			Name: "Acme Games",
			Role: "owner",
			Projects: []portalapi.ProjectInfo{
				{HumanID: "quick-red-fox", Name: "Space Miners", Type: portalapi.ProjectTierProduction},
				{HumanID: "fancy-gorgeous-bear", Name: "Card Battler", Type: portalapi.ProjectTierPreLaunch},
			},
		},
		{Name: "empty org", Role: "member"},
	}
}

// Organizations and their projects are listed by name ignoring case, whatever
// order the portal returns them in.
func TestSortOrgsAndProjects_SortsByName(t *testing.T) {
	orgs := testOrgs()
	sortOrgsAndProjects(orgs)

	var got []string
	for _, org := range orgs {
		got = append(got, org.Name)
		for _, project := range org.Projects {
			got = append(got, "  "+project.Name)
		}
	}
	want := []string{"Acme Games", "  Card Battler", "  Space Miners", "empty org", "Zeta Studio", "  Puzzle Proto"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %q\nwant    %q", got, want)
	}
}

// The JSON output groups projects by organization, with the CLI's own field
// names rather than the portal's. An organization without projects is kept,
// with an empty list rather than null.
func TestOrgListItems_GroupsByOrgWithCLIFieldNames(t *testing.T) {
	orgs := testOrgs()
	sortOrgsAndProjects(orgs)

	out, err := json.Marshal(orgListItems(orgs[:2]))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"organization":"Acme Games","role":"owner","projects":[` +
		`{"projectId":"fancy-gorgeous-bear","name":"Card Battler","tier":"pre-launch"},` +
		`{"projectId":"quick-red-fox","name":"Space Miners","tier":"production"}]},` +
		`{"organization":"empty org","role":"member","projects":[]}]`
	if string(out) != want {
		t.Errorf("json = %s\nwant   %s", out, want)
	}
}

// A missing project found from the current directory only drops the marker,
// but a --project path that does not resolve is an error, as for other commands.
func TestFindCurrentProjectID_ErrorsOnlyForExplicitPath(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Cleanup(func() { flagProjectConfigPath = "" })

	flagProjectConfigPath = ""
	if id, err := findCurrentProjectID(); id != "" || err != nil {
		t.Errorf("without --project: id = %q, err = %v; want \"\", nil", id, err)
	}

	flagProjectConfigPath = filepath.Join(t.TempDir(), "does-not-exist")
	if _, err := findCurrentProjectID(); err == nil {
		t.Error("with a bad --project path: got no error")
	}
}

// The project in metaplay-project.yaml is marked, and only that one.
func TestProjectsTable_MarksCurrentProject(t *testing.T) {
	projects := testOrgs()[1].Projects
	projects[1].UUID = "22222222-2222-4222-8222-222222222222"

	rows, marked := projectsTable(projects, "fancy-gorgeous-bear")
	want := [][]string{
		{"quick-red-fox", "Space Miners", "production"},
		{"fancy-gorgeous-bear *", "Card Battler", "pre-launch"},
	}
	if !reflect.DeepEqual(rows, want) || !marked {
		t.Errorf("rows = %q, marked = %v\nwant   %q, true", rows, marked, want)
	}

	if _, marked := projectsTable(projects, ""); marked {
		t.Error("marked a project with no current project")
	}
}

func TestProjectsSummary_Pluralizes(t *testing.T) {
	for want, counts := range map[string][2]int{
		"15 projects in 1 organization": {15, 1},
		"1 project in 2 organizations":  {1, 2},
		"0 projects in 1 organization":  {0, 1},
	} {
		if got := projectsSummary(counts[0], counts[1]); got != want {
			t.Errorf("projectsSummary(%d, %d) = %q, want %q", counts[0], counts[1], got, want)
		}
	}
}

// Columns line up under their headings, and lines carry no trailing spaces.
func TestRenderTextTable_AlignsColumns(t *testing.T) {
	columns := []textColumn{{"ID", nil}, {"NAME", nil}, {"LAST", nil}}
	lines := renderTextTable(columns, [][]string{
		{"long-identifier", "a", ""},
		{"x", "bbbbbb", "z"},
	})

	want := []string{
		"  ID               NAME    LAST",
		"  long-identifier  a",
		"  x                bbbbbb  z",
	}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("lines = %q\nwant    %q", lines, want)
	}
}

// Widths are measured on screen, not in bytes: 'ä' is one column wide and
// each CJK character two, so the next column still lines up.
func TestRenderTextTable_AlignsNonASCII(t *testing.T) {
	columns := []textColumn{{"NAME", nil}, {"TIER", nil}}
	lines := renderTextTable(columns, [][]string{
		{"Pelikäs", "free"},
		{"游戏", "custom"},
	})

	want := []string{
		"  NAME     TIER",
		"  Pelikäs  free",
		"  游戏     custom",
	}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("lines = %q\nwant    %q", lines, want)
	}
}

func TestGetProjects_JSONRequiresLoginWithoutPrompting(t *testing.T) {
	t.Chdir(t.TempDir())
	provider := useAuthProviderAt(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request while signed out: %s %s", r.Method, r.RequestURI)
	})
	previous := common.PortalBaseURL
	common.PortalBaseURL = strings.TrimSuffix(provider.TokenEndpoint, "/oauth2/token")
	defer func() { common.PortalBaseURL = previous }()
	defer tui.SetInteractiveMode(tui.IsInteractiveMode())
	tui.SetInteractiveMode(true)

	var stdout bytes.Buffer
	command := &cobra.Command{}
	command.SetContext(t.Context())
	command.SetOut(&stdout)
	err := (&getProjectsOpts{flagFormat: "json"}).Run(command)
	if e, ok := clierrors.AsCLIError(err); !ok || e.Message != "Login required" || !strings.Contains(e.Suggestion, provider.LoginCommand()) {
		t.Fatalf("expected login instructions, got %v", err)
	}
	if stdout.Len() != 0 {
		t.Errorf("unexpected stdout: %q", stdout.String())
	}
	if !tui.IsInteractiveMode() {
		t.Error("interactive mode was not restored")
	}
}

func runGetProjectsCLI(t *testing.T) {
	t.Helper()
	keyring.MockInit()
	provider, err := auth.NewDefaultAuthProvider()
	if err != nil {
		t.Fatal(err)
	}
	logIn(t, provider, time.Now().Add(time.Hour))
	os.Args = []string{"metaplay", "get", "projects", "--format=json", "--verbose", "--skip-version-check"}
	ExecuteContext(t.Context())
	os.Exit(0)
}

// Run the registered command in a child process because command errors call os.Exit.
func TestGetProjects_JSONOutsideProject(t *testing.T) {
	const child = "METAPLAY_TEST_GET_PROJECTS"
	if os.Getenv(child) == "1" {
		runGetProjectsCLI(t)
		return
	}

	useAuthProvider(t, time.Now().Add(time.Hour))
	const response = `{"organizations":[
			{"name":"Zulu","organizationUuid":"33333333-3333-4333-8333-333333333333","role":"admin","projects":[]},
			{"name":"Acme","organizationUuid":"11111111-1111-4111-8111-111111111111","role":"member","projects":[
				{"projectId":"blue-game","projectUuid":"22222222-2222-4222-8222-222222222222","name":"Demo","tier":"pre-launch","future":1}
			]}
		]}`
	const want = `[{"organization":"Acme","organizationUuid":"11111111-1111-4111-8111-111111111111","role":"member","projects":[` +
		`{"projectId":"blue-game","projectUuid":"22222222-2222-4222-8222-222222222222","name":"Demo","tier":"pre-launch"}]},` +
		`{"organization":"Zulu","organizationUuid":"33333333-3333-4333-8333-333333333333","role":"admin","projects":[]}]`
	for _, tc := range []struct {
		name                      string
		status                    int
		body, wantJSON, wantError string
	}{
		{"visible projects", 200, response, want, ""},
		{"older portal", 200, `{"organizations":[{"name":"Acme","role":"member","projects":[{"projectId":"blue-game","name":"Demo","tier":"free"}]}]}`,
			`[{"organization":"Acme","role":"member","projects":[{"projectId":"blue-game","name":"Demo","tier":"free"}]}]`, ""},
		{"no organizations", 200, `{"organizations":[]}`, "", "No accessible organizations found"},
		{"restricted", 403, `{"code":"FORBIDDEN","message":"Denied"}`, "", "403"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != "GET" || r.RequestURI != "/api/cli/v1/projects" || r.Header.Get("Authorization") == "" {
					t.Errorf("expected authenticated project listing, got %s %s", r.Method, r.RequestURI)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()

			cli := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestGetProjects_JSONOutsideProject$")
			cli.Dir = t.TempDir()
			cli.Env = append(os.Environ(), child+"=1", common.PortalBaseURLEnvVar+"="+server.URL)
			var stderr bytes.Buffer
			cli.Stderr = &stderr
			stdout, err := cli.Output()
			if requests.Load() != 1 || !strings.Contains(stderr.String(), server.URL) {
				t.Fatalf("expected one request and portal diagnostic, got %d requests: %v\n%s\n%s", requests.Load(), err, stdout, stderr.String())
			}
			if tc.wantError != "" {
				if cli.ProcessState.ExitCode() != 1 || len(stdout) != 0 || !strings.Contains(stderr.String(), tc.wantError) {
					t.Fatalf("expected exit 1 and %q on stderr, got %v, stdout %q, stderr %q", tc.wantError, err, stdout, stderr.String())
				}
				return
			}
			if err != nil {
				t.Fatalf("get projects: %v\n%s", err, stderr.String())
			}
			var compact bytes.Buffer
			if err := json.Compact(&compact, stdout); err != nil || compact.String() != tc.wantJSON {
				t.Errorf("json = %s\nwant   %s", stdout, tc.wantJSON)
			}
		})
	}
}

func TestGetProjectsAndChooseProject(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.RequestURI != "/api/cli/v1/projects" {
			t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
		}
		_, _ = io.WriteString(w, `{"organizations":[{"name":"Zulu","role":"admin","projects":[]},{"name":"Acme","role":"member","projects":[{"name":"Demo","projectId":"blue-game","tier":"pre-launch","future":1}]}]}`)
	}))
	defer server.Close()
	previous := common.PortalBaseURL
	common.PortalBaseURL = server.URL
	defer func() { common.PortalBaseURL = previous }()
	client := portalapi.NewClient(&auth.TokenSet{AccessToken: "test-token"})
	var buf bytes.Buffer
	command := &cobra.Command{}
	command.SetOut(&buf)
	if err := (&getProjectsOpts{flagFormat: "json"}).runWithClient(command, client, ""); err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, buf.Bytes()); err != nil {
		t.Fatal(err)
	}
	if compact.String() != `[{"organization":"Acme","role":"member","projects":[{"projectId":"blue-game","name":"Demo","tier":"pre-launch"}]},{"organization":"Zulu","role":"admin","projects":[]}]` {
		t.Errorf("got %s", buf.String())
	}
	if project, err := chooseOrgAndProject(client, "blue-game"); err != nil || project.HumanID != "blue-game" || project.Type != portalapi.ProjectTierPreLaunch {
		t.Fatalf("got %+v, %v", project, err)
	}
	if _, err := chooseOrgAndProject(client, "invisible"); err == nil {
		t.Error("selected inaccessible project")
	}
}

func TestProjectsWithoutOrganizations(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"organizations":[]}`)
	}))
	defer server.Close()
	previous := common.PortalBaseURL
	common.PortalBaseURL = server.URL
	defer func() { common.PortalBaseURL = previous }()
	client := portalapi.NewClient(&auth.TokenSet{AccessToken: "test-token"})
	check := func(err error) {
		t.Helper()
		e, ok := clierrors.AsCLIError(err)
		if !ok || e.Message != "No accessible organizations found" || e.Suggestion != "Create a new organization at https://portal.metaplay.dev, or request access to an existing one from your team" {
			t.Errorf("unexpected error: %+v", e)
		}
	}
	for _, format := range []string{"text", "json"} {
		var out bytes.Buffer
		command := &cobra.Command{}
		command.SetOut(&out)
		check((&getProjectsOpts{flagFormat: format}).runWithClient(command, client, ""))
		if out.Len() != 0 {
			t.Errorf("unexpected %s output: %s", format, out.String())
		}
	}
	_, err := chooseOrgAndProject(client, "blue-game")
	check(err)
}
