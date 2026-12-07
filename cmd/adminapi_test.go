/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/adminapi"
)

func requireCLIError(t *testing.T, err error, wantMessage string) *clierrors.CLIError {
	t.Helper()
	cliErr, ok := clierrors.AsCLIError(err)
	if !ok {
		t.Fatalf("expected a CLIError, got %T: %v", err, err)
	}
	if !strings.Contains(cliErr.Message, wantMessage) {
		t.Errorf("got message %q, want it to contain %q", cliErr.Message, wantMessage)
	}
	return cliErr
}

func TestCheckToolingPolicy(t *testing.T) {
	tests := []struct {
		name        string
		policy      *adminapi.ResourcePolicy
		op          toolingOperation
		wantMessage string // "" for allowed
	}{
		{"no policy, upload", nil, toolingOpUpload, ""},
		{"no policy, publish", nil, toolingOpPublish, ""},
		{"all allowed, upload", &adminapi.ResourcePolicy{AllowUpload: true, AllowPublish: true}, toolingOpUpload, ""},
		{"all allowed, publish", &adminapi.ResourcePolicy{AllowUpload: true, AllowPublish: true}, toolingOpPublish, ""},
		{"upload only, upload", &adminapi.ResourcePolicy{AllowUpload: true}, toolingOpUpload, ""},
		{"upload only, publish", &adminapi.ResourcePolicy{AllowUpload: true}, toolingOpPublish, "does not allow publishing"},
		{"nothing allowed, upload", &adminapi.ResourcePolicy{}, toolingOpUpload, "does not allow uploading"},
		{"nothing allowed, publish", &adminapi.ResourcePolicy{}, toolingOpPublish, "does not allow uploading"},
		{"publish without upload, publish", &adminapi.ResourcePolicy{AllowPublish: true}, toolingOpPublish, "does not allow uploading"},
		{"publish without upload, publish by id", &adminapi.ResourcePolicy{AllowPublish: true}, toolingOpPublishByID, ""},
		{"upload only, publish by id", &adminapi.ResourcePolicy{AllowUpload: true}, toolingOpPublishByID, "does not allow publishing"},
		{"no policy, publish by id", nil, toolingOpPublishByID, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := checkToolingPolicy(test.policy, test.op, gameConfigToolingResource)
			if test.wantMessage == "" {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
				return
			}
			_ = requireCLIError(t, err, test.wantMessage)
		})
	}

	// The publish refusal points to the upload + dashboard route.
	err := checkToolingPolicy(&adminapi.ResourcePolicy{AllowUpload: true}, toolingOpPublish, gameConfigToolingResource)
	if cliErr, _ := clierrors.AsCLIError(err); !strings.Contains(cliErr.Suggestion, "metaplay gameconfig upload") || !strings.Contains(cliErr.Suggestion, "LiveOps Dashboard") {
		t.Errorf("got suggestion %q", cliErr.Suggestion)
	}

	// The messages name the policy the server reported.
	_ = requireCLIError(t, checkToolingPolicy(&adminapi.ResourcePolicy{AllowUpload: true}, toolingOpPublish, gameConfigToolingResource),
		"tooling policy does not allow publishing game configs")
	_ = requireCLIError(t, checkToolingPolicy(&adminapi.ResourcePolicy{AllowUpload: true, FromUnityEditorPolicy: true}, toolingOpPublish, gameConfigToolingResource),
		"game config policy does not allow publishing game configs")
}

func TestToolingPublishConfirmation(t *testing.T) {
	prompt := "Players will see this immediately."
	empty := "  "
	tests := []struct {
		name        string
		policy      *adminapi.ResourcePolicy
		flagYes     bool
		interactive bool
		answer      bool
		wantAsked   bool
		wantOK      bool
		wantErr     string
	}{
		{"no policy, interactive, yes", nil, false, true, true, true, true, ""},
		{"no policy, interactive, no", nil, false, true, false, true, false, ""},
		{"no policy, --yes", nil, true, false, false, false, true, ""},
		{"no policy, non-interactive", nil, false, false, false, false, false, "--yes"},
		{"policy without prompt", &adminapi.ResourcePolicy{AllowUpload: true, AllowPublish: true}, false, false, false, false, true, ""},
		{"policy with blank prompt", &adminapi.ResourcePolicy{AllowUpload: true, AllowPublish: true, PublishPromptText: &empty}, false, false, false, false, true, ""},
		{"policy prompt, interactive, yes", &adminapi.ResourcePolicy{AllowUpload: true, AllowPublish: true, PublishPromptText: &prompt}, false, true, true, true, true, ""},
		{"policy prompt, interactive, no", &adminapi.ResourcePolicy{AllowUpload: true, AllowPublish: true, PublishPromptText: &prompt}, false, true, false, true, false, ""},
		{"policy prompt, --yes", &adminapi.ResourcePolicy{AllowUpload: true, AllowPublish: true, PublishPromptText: &prompt}, true, true, false, false, true, ""},
		{"policy prompt, non-interactive", &adminapi.ResourcePolicy{AllowUpload: true, AllowPublish: true, PublishPromptText: &prompt}, false, false, false, false, false, "--yes"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			asked := false
			ask := func(question string) (bool, error) {
				asked = true
				return test.answer, nil
			}
			ok, err := confirmToolingPublish(toolingPublishPrompt(test.policy, gameConfigToolingResource, "nimbly"), gameConfigToolingResource, test.flagYes, test.interactive, ask)
			if asked != test.wantAsked {
				t.Errorf("asked = %v, want %v", asked, test.wantAsked)
			}
			if test.wantErr != "" {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				cliErr, _ := clierrors.AsCLIError(err)
				if cliErr == nil || !strings.Contains(cliErr.Suggestion, test.wantErr) || !cliErr.IsUsageError() {
					t.Errorf("got error %+v, want a usage error suggesting %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ok != test.wantOK {
				t.Errorf("confirmed = %v, want %v", ok, test.wantOK)
			}
		})
	}

	// The server's prompt is shown as is; without a policy the prompt names the environment.
	if got := toolingPublishPrompt(&adminapi.ResourcePolicy{PublishPromptText: &prompt}, gameConfigToolingResource, "nimbly"); got != prompt {
		t.Errorf("got prompt %q, want %q", got, prompt)
	}
	if got := toolingPublishPrompt(nil, gameConfigToolingResource, "nimbly"); !strings.Contains(got, "'nimbly'") {
		t.Errorf("got prompt %q, want it to name the environment", got)
	}

	// An error from the question is returned.
	askErr := errors.New("confirmation canceled")
	_, err := confirmToolingPublish(prompt, gameConfigToolingResource, false, true, func(string) (bool, error) { return false, askErr })
	if !errors.Is(err, askErr) {
		t.Errorf("got error %v, want %v", err, askErr)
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
