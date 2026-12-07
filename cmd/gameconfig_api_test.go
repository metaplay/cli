/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/auth"
)

// recordedRequest is what a test server received.
type recordedRequest struct {
	method      string
	path        string // Escaped path
	query       url.Values
	contentType string
	authHeader  string
	body        []byte
}

// newGameConfigTestServer starts a server that records each request and responds with respond.
func newGameConfigTestServer(t *testing.T, respond func(w http.ResponseWriter, r *http.Request)) (*gameConfigAdminClient, *[]recordedRequest) {
	t.Helper()
	var requests []recordedRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, recordedRequest{
			method:      r.Method,
			path:        r.URL.EscapedPath(),
			query:       r.URL.Query(),
			contentType: r.Header.Get("Content-Type"),
			authHeader:  r.Header.Get("Authorization"),
			body:        body,
		})
		respond(w, r)
	}))
	t.Cleanup(server.Close)
	return newGameConfigAdminClient(&auth.TokenSet{AccessToken: "test-token"}, server.URL), &requests
}

func respondJSON(status int, body string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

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

func TestAdminAPIError(t *testing.T) {
	t.Run("structured error", func(t *testing.T) {
		client, _ := newGameConfigTestServer(t, respondJSON(http.StatusBadRequest, `{"error":{"message":"Parent mismatch","details":"Active config changed"}}`))
		_, err := listGameConfigs(context.Background(), client, false)
		cliErr := requireCLIError(t, err, "Failed to list game configs: Parent mismatch")
		if len(cliErr.Details) != 1 || cliErr.Details[0] != "Active config changed" {
			t.Errorf("got details %q", cliErr.Details)
		}
	})

	t.Run("structured error without details", func(t *testing.T) {
		client, _ := newGameConfigTestServer(t, respondJSON(http.StatusConflict, `{"error":{"message":"Nope"}}`))
		_, err := listGameConfigs(context.Background(), client, false)
		cliErr := requireCLIError(t, err, "Nope")
		if len(cliErr.Details) != 0 {
			t.Errorf("got details %q, want none", cliErr.Details)
		}
	})

	t.Run("opaque body", func(t *testing.T) {
		client, _ := newGameConfigTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<html>denied</html>"))
		})
		_, err := listGameConfigs(context.Background(), client, false)
		cliErr := requireCLIError(t, err, "status 403")
		if len(cliErr.Details) != 1 || cliErr.Details[0] != "<html>denied</html>" {
			t.Errorf("got details %q", cliErr.Details)
		}
		if cliErr.Suggestion == "" {
			t.Error("expected a permissions suggestion for 403")
		}
	})
}

func TestFetchGameConfigPolicy(t *testing.T) {
	t.Run("policy", func(t *testing.T) {
		client, requests := newGameConfigTestServer(t, respondJSON(http.StatusOK,
			`{"gameConfigPolicy":{"allowUpload":true,"allowPublish":false,"publishPromptText":"Production!"},"localizationPolicy":{"allowUpload":false}}`))
		policy, err := fetchGameConfigPolicy(context.Background(), client)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if policy == nil || !policy.AllowUpload || policy.AllowPublish || policy.PublishPromptText == nil || *policy.PublishPromptText != "Production!" {
			t.Errorf("got policy %+v", policy)
		}
		if got := (*requests)[0]; got.method != http.MethodGet || got.path != "/api/config/tooling" || got.authHeader != "Bearer test-token" {
			t.Errorf("unexpected request %+v", got)
		}
	})

	t.Run("field names in any case", func(t *testing.T) {
		client, _ := newGameConfigTestServer(t, respondJSON(http.StatusOK,
			`{"GameConfigPolicy":{"AllowUpload":true,"AllowPublish":true,"PublishPromptText":null}}`))
		policy, err := fetchGameConfigPolicy(context.Background(), client)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if policy == nil || !policy.AllowUpload || !policy.AllowPublish || policy.PublishPromptText != nil {
			t.Errorf("got policy %+v", policy)
		}
	})

	t.Run("older server without the endpoint", func(t *testing.T) {
		client, _ := newGameConfigTestServer(t, respondJSON(http.StatusNotFound, ``))
		policy, err := fetchGameConfigPolicy(context.Background(), client)
		if err != nil || policy != nil {
			t.Errorf("got policy %+v, error %v; want nil, nil", policy, err)
		}
	})

	t.Run("error", func(t *testing.T) {
		client, _ := newGameConfigTestServer(t, respondJSON(http.StatusUnauthorized, `{"error":{"message":"Not signed in"}}`))
		_, err := fetchGameConfigPolicy(context.Background(), client)
		_ = requireCLIError(t, err, "Not signed in")
	})
}

func TestCheckGameConfigPolicy(t *testing.T) {
	tests := []struct {
		name        string
		policy      *gameConfigPolicy
		op          gameConfigOperation
		wantMessage string // "" for allowed
	}{
		{"no policy, upload", nil, gameConfigOpUpload, ""},
		{"no policy, publish", nil, gameConfigOpPublish, ""},
		{"all allowed, upload", &gameConfigPolicy{AllowUpload: true, AllowPublish: true}, gameConfigOpUpload, ""},
		{"all allowed, publish", &gameConfigPolicy{AllowUpload: true, AllowPublish: true}, gameConfigOpPublish, ""},
		{"upload only, upload", &gameConfigPolicy{AllowUpload: true}, gameConfigOpUpload, ""},
		{"upload only, publish", &gameConfigPolicy{AllowUpload: true}, gameConfigOpPublish, "does not allow publishing"},
		{"nothing allowed, upload", &gameConfigPolicy{}, gameConfigOpUpload, "does not allow uploading"},
		{"nothing allowed, publish", &gameConfigPolicy{}, gameConfigOpPublish, "does not allow uploading"},
		{"publish without upload, publish", &gameConfigPolicy{AllowPublish: true}, gameConfigOpPublish, "does not allow uploading"},
		{"publish without upload, publish by id", &gameConfigPolicy{AllowPublish: true}, gameConfigOpPublishByID, ""},
		{"upload only, publish by id", &gameConfigPolicy{AllowUpload: true}, gameConfigOpPublishByID, "does not allow publishing"},
		{"no policy, publish by id", nil, gameConfigOpPublishByID, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := checkGameConfigPolicy(test.policy, test.op)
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
	err := checkGameConfigPolicy(&gameConfigPolicy{AllowUpload: true}, gameConfigOpPublish)
	if cliErr, _ := clierrors.AsCLIError(err); !strings.Contains(cliErr.Suggestion, "metaplay gameconfig upload") || !strings.Contains(cliErr.Suggestion, "LiveOps Dashboard") {
		t.Errorf("got suggestion %q", cliErr.Suggestion)
	}
}

func TestGameConfigPublishConfirmation(t *testing.T) {
	prompt := "Players will see this immediately."
	empty := "  "
	tests := []struct {
		name        string
		policy      *gameConfigPolicy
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
		{"policy without prompt", &gameConfigPolicy{AllowUpload: true, AllowPublish: true}, false, false, false, false, true, ""},
		{"policy with blank prompt", &gameConfigPolicy{AllowUpload: true, AllowPublish: true, PublishPromptText: &empty}, false, false, false, false, true, ""},
		{"policy prompt, interactive, yes", &gameConfigPolicy{AllowUpload: true, AllowPublish: true, PublishPromptText: &prompt}, false, true, true, true, true, ""},
		{"policy prompt, interactive, no", &gameConfigPolicy{AllowUpload: true, AllowPublish: true, PublishPromptText: &prompt}, false, true, false, true, false, ""},
		{"policy prompt, --yes", &gameConfigPolicy{AllowUpload: true, AllowPublish: true, PublishPromptText: &prompt}, true, true, false, false, true, ""},
		{"policy prompt, non-interactive", &gameConfigPolicy{AllowUpload: true, AllowPublish: true, PublishPromptText: &prompt}, false, false, false, false, false, "--yes"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			asked := false
			ask := func(question string) (bool, error) {
				asked = true
				return test.answer, nil
			}
			ok, err := confirmGameConfigPublish(gameConfigPublishPrompt(test.policy, "nimbly"), test.flagYes, test.interactive, ask)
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
	if got := gameConfigPublishPrompt(&gameConfigPolicy{PublishPromptText: &prompt}, "nimbly"); got != prompt {
		t.Errorf("got prompt %q, want %q", got, prompt)
	}
	if got := gameConfigPublishPrompt(nil, "nimbly"); !strings.Contains(got, "'nimbly'") {
		t.Errorf("got prompt %q, want it to name the environment", got)
	}

	// An error from the question is returned.
	askErr := errors.New("confirmation canceled")
	_, err := confirmGameConfigPublish(prompt, false, true, func(string) (bool, error) { return false, askErr })
	if !errors.Is(err, askErr) {
		t.Errorf("got error %v, want %v", err, askErr)
	}
}

func TestListGameConfigs(t *testing.T) {
	client, requests := newGameConfigTestServer(t, respondJSON(http.StatusOK, `[
		{"id":"aaa","name":"First","description":"d","isActive":true,"isArchived":false,"bestEffortStatus":"Success","buildStartedAt":"2026-01-02T03:04:05Z","publishedAt":"2026-01-02T04:00:00.123Z"},
		{"Id":"bbb","IsArchived":true,"BestEffortStatus":"Failed","BuildStartedAt":null,"extraField":{"x":1}},
		{"id":"ccc","bestEffortStatus":3,"publishedAt":"not a time"}
	]`))

	entries, err := listGameConfigs(context.Background(), client, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := (*requests)[0]; got.method != http.MethodGet || got.path != "/api/gameConfig" || got.query.Has("showArchived") {
		t.Errorf("unexpected request %+v", got)
	}
	if len(entries) != 3 || entries[0].ID != "aaa" || !entries[0].IsActive || entries[1].ID != "bbb" || !entries[1].IsArchived {
		t.Fatalf("unexpected entries %+v", entries)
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

	// --show-archived adds the query parameter.
	if _, err := listGameConfigs(context.Background(), client, true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := (*requests)[1].query.Get("showArchived"); got != "true" {
		t.Errorf("showArchived = %q, want 'true'", got)
	}
}

func TestUploadGameConfig(t *testing.T) {
	archive := []byte{0x00, 0x01, 0xfe, 0xff, 'M', 'P', 'A'}

	t.Run("upload", func(t *testing.T) {
		client, requests := newGameConfigTestServer(t, respondJSON(http.StatusOK, `{"id":"new-id"}`))
		id, err := uploadGameConfig(context.Background(), client, archive, gameConfigUploadParams{
			name:        "Summer & sun",
			description: "a=b?c",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if id != "new-id" {
			t.Errorf("got id %q", id)
		}
		got := (*requests)[0]
		if got.method != http.MethodPost || got.path != "/api/gameConfig" {
			t.Errorf("unexpected request %s %s", got.method, got.path)
		}
		if got.contentType != "application/octet-stream" || string(got.body) != string(archive) || got.authHeader != "Bearer test-token" {
			t.Errorf("unexpected content type %q, body %v, auth %q", got.contentType, got.body, got.authHeader)
		}
		wantQuery := url.Values{
			"client":      {"metaplay-cli"},
			"setAsActive": {"false"},
			"name":        {"Summer & sun"},
			"description": {"a=b?c"},
		}
		if got.query.Encode() != wantQuery.Encode() {
			t.Errorf("got query %q, want %q", got.query.Encode(), wantQuery.Encode())
		}
	})

	t.Run("publish", func(t *testing.T) {
		client, requests := newGameConfigTestServer(t, respondJSON(http.StatusOK, `{"Id":"new-id"}`))
		id, err := uploadGameConfig(context.Background(), client, archive, gameConfigUploadParams{publish: true, kickConnectedClients: true})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if id != "new-id" {
			t.Errorf("got id %q", id)
		}
		wantQuery := url.Values{
			"client":                {"metaplay-cli"},
			"setAsActive":           {"true"},
			"parentMustMatchActive": {"true"},
			"kickConnectedClients":  {"true"},
		}
		if got := (*requests)[0].query; got.Encode() != wantQuery.Encode() {
			t.Errorf("got query %q, want %q", got.Encode(), wantQuery.Encode())
		}
	})

	t.Run("server error is not retried", func(t *testing.T) {
		client, requests := newGameConfigTestServer(t, respondJSON(http.StatusInternalServerError, `{"error":{"message":"Build failed","details":"Sheet X"}}`))
		_, err := uploadGameConfig(context.Background(), client, archive, gameConfigUploadParams{publish: true})
		cliErr := requireCLIError(t, err, "Failed to publish the game config: Build failed")
		if len(cliErr.Details) != 1 || cliErr.Details[0] != "Sheet X" {
			t.Errorf("got details %q", cliErr.Details)
		}
		if len(*requests) != 1 {
			t.Errorf("got %d requests, want 1", len(*requests))
		}
	})

	t.Run("response without id", func(t *testing.T) {
		client, _ := newGameConfigTestServer(t, respondJSON(http.StatusOK, `{}`))
		_, err := uploadGameConfig(context.Background(), client, archive, gameConfigUploadParams{})
		_ = requireCLIError(t, err, "unexpected response")
	})
}

func TestPublishGameConfigByID(t *testing.T) {
	client, requests := newGameConfigTestServer(t, respondJSON(http.StatusOK, ``))
	if err := publishGameConfigByID(context.Background(), client, "cfg-1", false); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := (*requests)[0]
	if got.method != http.MethodPost || got.path != "/api/gameConfig/publish" || !strings.HasPrefix(got.contentType, "application/json") {
		t.Errorf("unexpected request %s %s (%s)", got.method, got.path, got.contentType)
	}
	wantQuery := url.Values{"client": {"metaplay-cli"}, "kickConnectedClients": {"false"}}
	if got.query.Encode() != wantQuery.Encode() {
		t.Errorf("got query %q, want %q", got.query.Encode(), wantQuery.Encode())
	}
	var body map[string]string
	if err := json.Unmarshal(got.body, &body); err != nil || len(body) != 1 || body["id"] != "cfg-1" {
		t.Errorf("got body %s", got.body)
	}
}

func TestDownloadGameConfig(t *testing.T) {
	archive := []byte{0x00, 0xff, 0x10}
	client, requests := newGameConfigTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("GameConfig-Id", "active-id")
		_, _ = w.Write(archive)
	})

	got, id, err := downloadGameConfig(context.Background(), client, gameConfigDownloadID("active"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got) != string(archive) || id != "active-id" {
		t.Errorf("got archive %v, id %q", got, id)
	}
	if path := (*requests)[0].path; path != "/api/gameConfig/$active/download" && path != "/api/gameConfig/%24active/download" {
		t.Errorf("unexpected path %q", path)
	}

	// An id with characters that need escaping stays one path segment.
	if _, _, err := downloadGameConfig(context.Background(), client, "a/b c"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if path := (*requests)[1].path; path != "/api/gameConfig/a%2Fb%20c/download" {
		t.Errorf("unexpected path %q", path)
	}

	t.Run("not found", func(t *testing.T) {
		client, _ := newGameConfigTestServer(t, respondJSON(http.StatusNotFound, `{"error":{"message":"No such config"}}`))
		_, _, err := downloadGameConfig(context.Background(), client, "missing")
		_ = requireCLIError(t, err, "No such config")
	})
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

// respondByPath responds with the handler for the request's path, or 404 if there is none.
func respondByPath(handlers map[string]func(w http.ResponseWriter, r *http.Request)) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if handler, ok := handlers[r.URL.Path]; ok {
			handler(w, r)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestFetchGameConfigPolicy_FallbackChain(t *testing.T) {
	const toolingBody = `{"$type":"Metaplay.Server.AdminApi.Controllers.ConfigController+ToolingConfig",
		"gameConfigPolicy":{"$type":"Metaplay.Server.GameConfigToolingPolicy","allowUpload":true,"allowPublish":false,"publishPromptText":null},
		"localizationPolicy":{"$type":"x","allowUpload":true,"allowPublish":true,"publishPromptText":null}}`
	const editorBody = `{"$type":"Metaplay.Server.AdminApi.Controllers.ConfigController+UnityEditorConfig",
		"gameConfigPolicy":{"$type":"x","allowUploadFromEditor":true,"allowPublishFromEditor":false,"publishPromptText":"Careful!"},
		"localizationPolicy":{"allowUploadFromEditor":false,"allowPublishFromEditor":false,"publishPromptText":null}}`

	t.Run("tooling policy", func(t *testing.T) {
		client, requests := newGameConfigTestServer(t, respondByPath(map[string]func(http.ResponseWriter, *http.Request){
			"/api/config/tooling":     respondJSON(http.StatusOK, toolingBody),
			"/api/config/unityEditor": respondJSON(http.StatusOK, editorBody),
		}))
		policy, err := fetchGameConfigPolicy(context.Background(), client)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if policy == nil || !policy.AllowUpload || policy.AllowPublish || policy.PublishPromptText != nil {
			t.Fatalf("got policy %+v", policy)
		}
		if len(*requests) != 1 {
			t.Errorf("got %d requests, want only the tooling one", len(*requests))
		}
		_ = requireCLIError(t, checkGameConfigPolicy(policy, gameConfigOpPublish), "tooling policy does not allow publishing")
	})

	t.Run("older server with the Unity editor policy", func(t *testing.T) {
		client, requests := newGameConfigTestServer(t, respondByPath(map[string]func(http.ResponseWriter, *http.Request){
			"/api/config/unityEditor": respondJSON(http.StatusOK, editorBody),
		}))
		policy, err := fetchGameConfigPolicy(context.Background(), client)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if policy == nil || !policy.AllowUpload || policy.AllowPublish || policy.PublishPromptText == nil || *policy.PublishPromptText != "Careful!" {
			t.Fatalf("got policy %+v", policy)
		}
		if len(*requests) != 2 || (*requests)[0].path != "/api/config/tooling" || (*requests)[1].path != "/api/config/unityEditor" {
			t.Errorf("unexpected requests %+v", *requests)
		}
		if err := checkGameConfigPolicy(policy, gameConfigOpUpload); err != nil {
			t.Errorf("upload: unexpected error: %v", err)
		}
		_ = requireCLIError(t, checkGameConfigPolicy(policy, gameConfigOpPublish), "game config policy does not allow publishing")
		if got := gameConfigPublishPrompt(policy, "nimbly"); got != "Careful!" {
			t.Errorf("got prompt %q", got)
		}
	})

	t.Run("older server refusing uploads from the editor", func(t *testing.T) {
		client, _ := newGameConfigTestServer(t, respondByPath(map[string]func(http.ResponseWriter, *http.Request){
			"/api/config/unityEditor": respondJSON(http.StatusOK, `{"gameConfigPolicy":{"allowUploadFromEditor":false,"allowPublishFromEditor":true}}`),
		}))
		policy, err := fetchGameConfigPolicy(context.Background(), client)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		_ = requireCLIError(t, checkGameConfigPolicy(policy, gameConfigOpUpload), "does not allow uploading")
	})

	t.Run("no policy endpoints", func(t *testing.T) {
		client, requests := newGameConfigTestServer(t, respondByPath(nil))
		policy, err := fetchGameConfigPolicy(context.Background(), client)
		if err != nil || policy != nil {
			t.Fatalf("got policy %+v, error %v; want nil, nil", policy, err)
		}
		if len(*requests) != 2 {
			t.Errorf("got %d requests, want 2", len(*requests))
		}
		// No check, but publishing is still confirmed.
		if gameConfigPublishPrompt(policy, "nimbly") == "" {
			t.Error("expected a publish confirmation without a policy")
		}
	})

	t.Run("Unity editor policy error", func(t *testing.T) {
		client, _ := newGameConfigTestServer(t, respondByPath(map[string]func(http.ResponseWriter, *http.Request){
			"/api/config/unityEditor": respondJSON(http.StatusForbidden, `{"error":{"statusCode":403,"message":"No access"}}`),
		}))
		_, err := fetchGameConfigPolicy(context.Background(), client)
		_ = requireCLIError(t, err, "Failed to fetch the game server's Unity editor policy: No access")
	})
}

func TestGameConfigPublish_ServerPolicyRefusal(t *testing.T) {
	const refusal = `{"$type":"x","error":{"statusCode":403,"message":"Publishing game configs from tools is disabled","details":"Set Tooling:AllowGameConfigPublish to allow it"}}`

	t.Run("upload and publish", func(t *testing.T) {
		client, requests := newGameConfigTestServer(t, respondJSON(http.StatusForbidden, refusal))
		_, err := uploadGameConfig(context.Background(), client, []byte("archive"), gameConfigUploadParams{publish: true})
		cliErr := requireCLIError(t, err, "Failed to publish the game config: Publishing game configs from tools is disabled")
		if len(cliErr.Details) != 1 || cliErr.Details[0] != "Set Tooling:AllowGameConfigPublish to allow it" {
			t.Errorf("got details %q", cliErr.Details)
		}
		if cliErr.Suggestion != "" {
			t.Errorf("got suggestion %q, want none: the server's message explains the refusal", cliErr.Suggestion)
		}
		if len(*requests) != 1 {
			t.Errorf("got %d requests, want 1", len(*requests))
		}
	})

	t.Run("publish by id", func(t *testing.T) {
		client, _ := newGameConfigTestServer(t, respondJSON(http.StatusForbidden, refusal))
		err := publishGameConfigByID(context.Background(), client, "cfg-1", false)
		cliErr := requireCLIError(t, err, "Publishing game configs from tools is disabled")
		if len(cliErr.Details) != 1 {
			t.Errorf("got details %q", cliErr.Details)
		}
	})
}
