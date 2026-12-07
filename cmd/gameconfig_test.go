/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/hashicorp/go-version"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/adminapi"
	"github.com/metaplay/cli/pkg/metaproj"
	"gopkg.in/yaml.v3"
)

func TestGameConfigServerArgs(t *testing.T) {
	tests := []struct {
		name       string
		subcommand string
		opts       gameConfigServerOptions
		want       []string
	}{
		{
			name:       "build with two shared archives",
			subcommand: "build",
			opts: gameConfigServerOptions{
				sources:        "/p/Src",
				staticArchive:  "/p/Static.mpa",
				sharedArchives: []string{"/p/a/Shared.mpa", "/p/b/Shared.mpa"},
			},
			want: []string{"run", "--no-build", "--", "--MetaplayGameConfig", "build", "--sources", "/p/Src", "--static", "/p/Static.mpa", "--shared", "/p/a/Shared.mpa", "--shared", "/p/b/Shared.mpa"},
		},
		{
			name:       "validate",
			subcommand: "validate",
			opts:       gameConfigServerOptions{sources: "/p/Src"},
			want:       []string{"run", "--no-build", "--", "--MetaplayGameConfig", "validate", "--sources", "/p/Src"},
		},
		{
			name:       "verify",
			subcommand: "verify",
			opts: gameConfigServerOptions{
				sources:        "/p/Src",
				staticArchive:  "/p/Static.mpa",
				sharedArchives: []string{"/p/Shared.mpa"},
			},
			want: []string{"run", "--no-build", "--", "--MetaplayGameConfig", "verify", "--sources", "/p/Src", "--static", "/p/Static.mpa", "--shared", "/p/Shared.mpa"},
		},
		{
			name:       "print",
			subcommand: "print",
			opts:       gameConfigServerOptions{archive: "/p/My Archive.mpa"},
			want:       []string{"run", "--no-build", "--", "--MetaplayGameConfig", "print", "--archive", "/p/My Archive.mpa"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := gameConfigServerArgs(test.subcommand, test.opts)
			if !reflect.DeepEqual(got, test.want) {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

// TestGameConfigHelperProcess is not a real test: exitErrorWithCode runs it in a child process
// to get an *exec.ExitError with a chosen exit code.
func TestGameConfigHelperProcess(t *testing.T) {
	code := os.Getenv("GAMECONFIG_HELPER_EXIT_CODE")
	if code == "" {
		return
	}
	exitCode, _ := strconv.Atoi(code)
	os.Exit(exitCode)
}

func exitErrorWithCode(t *testing.T, exitCode int) error {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestGameConfigHelperProcess$")
	cmd.Env = append(os.Environ(), fmt.Sprintf("GAMECONFIG_HELPER_EXIT_CODE=%d", exitCode))
	err := cmd.Run()
	if _, ok := errors.AsType[*exec.ExitError](err); !ok {
		t.Fatalf("expected an *exec.ExitError, got %v", err)
	}
	// Wrap like execChildInteractive does.
	return fmt.Errorf("binary exited with error: %w", err)
}

func TestGameConfigServerError(t *testing.T) {
	if err := gameConfigServerError("build", nil); err != nil {
		t.Errorf("nil error: got %v", err)
	}

	tests := []struct {
		name        string
		subcommand  string
		exitCode    int
		wantMessage string
	}{
		{"build failure", "build", 1, "Game config build failed"},
		{"validation failure", "validate", 1, "Game config validation failed"},
		{"verify mismatch", "verify", 1, "do not match the sources"},
		{"print failure", "print", 1, "Game config print failed"},
		{"usage error", "build", 2, "rejected the 'gameconfig build' arguments"},
		{"other exit code", "verify", 3, "Failed to run the game server's game config verify"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := gameConfigServerError(test.subcommand, exitErrorWithCode(t, test.exitCode))
			cliErr, ok := clierrors.AsCLIError(err)
			if !ok {
				t.Fatalf("expected a CLIError, got %T: %v", err, err)
			}
			if !strings.Contains(cliErr.Message, test.wantMessage) {
				t.Errorf("got message %q, want it to contain %q", cliErr.Message, test.wantMessage)
			}
			if clierrors.GetExitCode(err) != 1 {
				t.Errorf("got CLI exit code %d, want 1", clierrors.GetExitCode(err))
			}
		})
	}

	t.Run("interrupt passes through", func(t *testing.T) {
		signaled := &SignaledError{Signal: syscall.SIGTERM, Err: errors.New("binary exited with error")}
		if err := gameConfigServerError("build", signaled); err != signaled { //nolint:errorlint // identity is the point
			t.Errorf("got %v, want the SignaledError unchanged", err)
		}
	})
}

// newGameConfigCmdTestProject creates a project in a temporary working directory, with the
// project at 'proj' and its config parsed from yamlText.
func newGameConfigCmdTestProject(t *testing.T, yamlText string) (*metaproj.MetaplayProject, string) {
	t.Helper()
	workDir := t.TempDir()
	t.Chdir(workDir)
	// Resolve symlinks (eg, macOS /var -> /private/var) so that expected paths match filepath.Abs.
	workDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workDir, "proj", "GameConfigSource"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workDir, "OtherSource"), 0o755); err != nil {
		t.Fatal(err)
	}

	project := newGameConfigTestProjectFromYAML(t, "proj", yamlText)
	return project, workDir
}

func newGameConfigTestProjectFromYAML(t *testing.T, relativeDir string, yamlText string) *metaproj.MetaplayProject {
	t.Helper()
	var config metaproj.ProjectConfig
	if err := yaml.Unmarshal([]byte(yamlText), &config); err != nil {
		t.Fatalf("failed to parse project config: %v", err)
	}
	project, err := metaproj.NewMetaplayProject(relativeDir, &config)
	if err != nil {
		t.Fatal(err)
	}
	return project
}

func TestResolveGameConfigArchiveOptions_FromProject(t *testing.T) {
	project, workDir := newGameConfigCmdTestProject(t, `
backendDir: Backend
gameConfig:
  sourceDir: GameConfigSource
  sharedArchives:
    - WebClient/wwwroot/SharedGameConfig.mpa
    - Client/SharedGameConfig.mpa
`)
	opts, err := resolveGameConfigArchiveOptions(project, "", "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := gameConfigServerOptions{
		sources:       filepath.Join(workDir, "proj", "GameConfigSource"),
		staticArchive: filepath.Join(workDir, "proj", "Backend", "Server", "GameConfig", "StaticGameConfig.mpa"),
		sharedArchives: []string{
			filepath.Join(workDir, "proj", "WebClient", "wwwroot", "SharedGameConfig.mpa"),
			filepath.Join(workDir, "proj", "Client", "SharedGameConfig.mpa"),
		},
	}
	if !reflect.DeepEqual(opts, want) {
		t.Errorf("got %+v, want %+v", opts, want)
	}
}

func TestResolveGameConfigArchiveOptions_FlagsOverrideProject(t *testing.T) {
	project, workDir := newGameConfigCmdTestProject(t, `
backendDir: Backend
gameConfig:
  sourceDir: GameConfigSource
  staticArchive: Static.mpa
  sharedArchives:
    - Shared.mpa
`)
	absShared := filepath.Join(workDir, "abs", "Shared.mpa")
	opts, err := resolveGameConfigArchiveOptions(project, "OtherSource", filepath.Join("out", "Static.mpa"), []string{"Shared1.mpa", absShared})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Flag paths are relative to the working directory, not to the project.
	want := gameConfigServerOptions{
		sources:        filepath.Join(workDir, "OtherSource"),
		staticArchive:  filepath.Join(workDir, "out", "Static.mpa"),
		sharedArchives: []string{filepath.Join(workDir, "Shared1.mpa"), absShared},
	}
	if !reflect.DeepEqual(opts, want) {
		t.Errorf("got %+v, want %+v", opts, want)
	}
}

func TestResolveGameConfigArchiveOptions_Errors(t *testing.T) {
	tests := []struct {
		name        string
		yaml        string
		flagSources string
		wantMessage string
	}{
		{
			name:        "source dir does not exist",
			yaml:        "backendDir: Backend\nunityProjectDir: Unity\ngameConfig:\n  sourceDir: Missing\n",
			wantMessage: "does not exist",
		},
		{
			name:        "source flag does not exist",
			yaml:        "backendDir: Backend\nunityProjectDir: Unity\n",
			flagSources: "Missing",
			wantMessage: "does not exist",
		},
		{
			name:        "no shared archive location",
			yaml:        "backendDir: Backend\ngameConfig:\n  sourceDir: GameConfigSource\n",
			wantMessage: "Shared game config archive location is not configured",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			project, _ := newGameConfigCmdTestProject(t, test.yaml)
			_, err := resolveGameConfigArchiveOptions(project, test.flagSources, "", nil)
			if err == nil || !strings.Contains(err.Error(), test.wantMessage) {
				t.Errorf("got error %v, want it to contain %q", err, test.wantMessage)
			}
		})
	}
}

// A project built from Google Sheets has no source directory. The game server reports it if
// the build turns out to read local files.
func TestResolveGameConfigArchiveOptions_NoSourceDir(t *testing.T) {
	project, _ := newGameConfigCmdTestProject(t, "backendDir: Backend\nunityProjectDir: Unity\n")
	opts, err := resolveGameConfigArchiveOptions(project, "", "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if opts.sources != "" {
		t.Errorf("got sources %q, want none", opts.sources)
	}
	if args := gameConfigServerArgs("build", opts); slices.Contains(args, "--sources") {
		t.Errorf("got args %v, want no --sources", args)
	}
}

func TestResolveGameConfigSharedArchives_UnityDefault(t *testing.T) {
	project, workDir := newGameConfigCmdTestProject(t, "backendDir: Backend\nunityProjectDir: Unity\n")
	got, err := resolveGameConfigSharedArchives(project, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{filepath.Join(workDir, "proj", "Unity", "Assets", "StreamingAssets", "SharedGameConfig.mpa")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCheckGameConfigSdkVersion(t *testing.T) {
	tests := []struct {
		version     string
		wantRelease string // "" for accepted
	}{
		{"32.0.0", "32"},
		{"39.0.0", "39"},
		{"39.9.9", "39"},
		{"39.0.0-pre", "39"},
		{"40.0.0-pre", ""},
		{"40.0.0-rc.1", ""},
		{"40.0.0", ""},
		{"40.2.1", ""},
		{"41.0.0", ""},
		{"41.0.0-pre", ""},
	}
	for _, test := range tests {
		t.Run(test.version, func(t *testing.T) {
			err := checkGameConfigSdkVersion(version.Must(version.NewVersion(test.version)), "build")
			if test.wantRelease == "" {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
				return
			}
			cliErr, ok := clierrors.AsCLIError(err)
			if !ok {
				t.Fatalf("expected a CLIError, got %T: %v", err, err)
			}
			wantMessage := "'metaplay gameconfig build' needs Metaplay SDK Release 40 or later. This project uses Release " + test.wantRelease + "."
			if cliErr.Message != wantMessage {
				t.Errorf("got message %q, want %q", cliErr.Message, wantMessage)
			}
			if !strings.Contains(cliErr.Suggestion, "Unity editor") || clierrors.GetExitCode(err) != 1 {
				t.Errorf("got suggestion %q, exit code %d", cliErr.Suggestion, clierrors.GetExitCode(err))
			}
		})
	}
}

// gameConfigTestVersionYAML is a valid MetaplaySDK/version.yaml with sdkVersion %s.
const gameConfigTestVersionYAML = `sdkVersion: %s
defaultDotnetRuntimeVersion: "10.0"
defaultServerChartVersion: 0.8.0
defaultBotClientChartVersion: 0.8.0
minInfraVersion: 0.6.0
minServerChartVersion: 0.8.0
minBotClientChartVersion: 0.8.0
minDotnetSdkVersion: 10.0.100
nodeVersion: 22.0.0
pnpmVersion: 10.0.0
`

func TestRequireGameConfigSdkVersion(t *testing.T) {
	tests := []struct {
		name        string
		versionYAML string // "" for no SDK directory
		wantErr     string // "" for accepted
	}{
		{"prerelease of 40", fmt.Sprintf(gameConfigTestVersionYAML, "40.0.0-pre"), ""},
		{"release 40", fmt.Sprintf(gameConfigTestVersionYAML, "40.0.0"), ""},
		{"release 39", fmt.Sprintf(gameConfigTestVersionYAML, "39.1.0"), "This project uses Release 39."},
		{"no SDK", "", "Could not read the project's Metaplay SDK version"},
		{"broken version.yaml", "sdkVersion: [not a version", "Could not read the project's Metaplay SDK version"},
		{"version.yaml without sdkVersion", "defaultDotnetRuntimeVersion: \"10.0\"\n", "Could not read the project's Metaplay SDK version"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			project, workDir := newGameConfigCmdTestProject(t, "sdkRootDir: MetaplaySDK\nbackendDir: Backend\n")
			if test.versionYAML != "" {
				sdkDir := filepath.Join(workDir, "proj", "MetaplaySDK")
				if err := os.MkdirAll(sdkDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(sdkDir, "version.yaml"), []byte(test.versionYAML), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			err := requireGameConfigSdkVersion(project, "verify")
			if test.wantErr == "" {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Errorf("got error %v, want it to contain %q", err, test.wantErr)
			}
			if clierrors.GetExitCode(err) != 1 {
				t.Errorf("got exit code %d, want 1", clierrors.GetExitCode(err))
			}
		})
	}
}

func TestRenderGameConfigTable(t *testing.T) {
	var entries []adminapi.GameConfigEntry
	if err := json.Unmarshal([]byte(`[
		{"id":"aaa","name":"First","isActive":true,"isArchived":false,"bestEffortStatus":"Success","buildStartedAt":"2026-01-02T03:04:05Z","publishedAt":"2026-01-02T04:00:00.123Z"},
		{"id":"bbb","isArchived":true,"bestEffortStatus":"Failed","buildStartedAt":null},
		{"id":"ccc","bestEffortStatus":3,"publishedAt":"not a time"}
	]`), &entries); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	lines := renderGameConfigTable(entries)
	if len(lines) != 4 {
		t.Fatalf("got %d lines, want 4: %q", len(lines), lines)
	}
	for _, want := range []string{"*", "aaa", "First", "Success"} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("active row %q does not contain %q", lines[1], want)
		}
	}
	if strings.Contains(lines[2], "*") || !strings.Contains(lines[2], "Failed (archived)") {
		t.Errorf("archived row %q", lines[2])
	}
	if !strings.Contains(lines[3], "not a time") || !strings.Contains(lines[3], " 3 ") {
		t.Errorf("tolerant row %q", lines[3])
	}
}

func TestGameConfigDownloadID(t *testing.T) {
	for arg, want := range map[string]string{"": "$active", "active": "$active", "cfg-1": "cfg-1"} {
		if got := gameConfigDownloadID(arg); got != want {
			t.Errorf("gameConfigDownloadID(%q) = %q, want %q", arg, got, want)
		}
	}
}

func TestResolveGameConfigUploadFile(t *testing.T) {
	_, err := resolveGameConfigUploadFile(nil, "")
	cliErr := requireCLIError(t, err, "No game config archive given")
	if !cliErr.IsUsageError() {
		t.Error("expected a usage error")
	}

	project, workDir := newGameConfigCmdTestProject(t, "backendDir: Backend\n")
	got, err := resolveGameConfigUploadFile(project, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := workDir + "/proj/Backend/Server/GameConfig/StaticGameConfig.mpa"; got != filepath.FromSlash(want) {
		t.Errorf("got %q, want %q", got, filepath.FromSlash(want))
	}

	got, err = resolveGameConfigUploadFile(nil, "x.mpa")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := workDir + "/x.mpa"; got != filepath.FromSlash(want) {
		t.Errorf("got %q, want %q", got, filepath.FromSlash(want))
	}
}
