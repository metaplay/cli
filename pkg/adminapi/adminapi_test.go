/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package adminapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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

// newTestServer starts a server that records each request and responds with respond.
func newTestServer(t *testing.T, respond func(w http.ResponseWriter, r *http.Request)) (*Client, *[]recordedRequest) {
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
	return NewClient(&auth.TokenSet{AccessToken: "test-token"}, server.URL), &requests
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

func TestResponseError(t *testing.T) {
	t.Run("structured error", func(t *testing.T) {
		client, _ := newTestServer(t, respondJSON(http.StatusBadRequest, `{"error":{"message":"Parent mismatch","details":"Active config changed"}}`))
		_, err := client.ListGameConfigs(context.Background(), false)
		cliErr := requireCLIError(t, err, "Failed to list game configs: Parent mismatch")
		if len(cliErr.Details) != 1 || cliErr.Details[0] != "Active config changed" {
			t.Errorf("got details %q", cliErr.Details)
		}
	})

	t.Run("structured error without details", func(t *testing.T) {
		client, _ := newTestServer(t, respondJSON(http.StatusConflict, `{"error":{"message":"Nope"}}`))
		_, err := client.ListGameConfigs(context.Background(), false)
		cliErr := requireCLIError(t, err, "Nope")
		if len(cliErr.Details) != 0 {
			t.Errorf("got details %q, want none", cliErr.Details)
		}
	})

	t.Run("opaque body", func(t *testing.T) {
		client, _ := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<html>denied</html>"))
		})
		_, err := client.ListGameConfigs(context.Background(), false)
		cliErr := requireCLIError(t, err, "status 403")
		if len(cliErr.Details) != 1 || cliErr.Details[0] != "<html>denied</html>" {
			t.Errorf("got details %q", cliErr.Details)
		}
		if cliErr.Suggestion == "" {
			t.Error("expected a permissions suggestion for 403")
		}
	})

	// A write that the authentication proxy redirects to a login page must fail, not succeed.
	t.Run("redirect", func(t *testing.T) {
		client, requests := newTestServer(t, respondByPath(map[string]func(w http.ResponseWriter, r *http.Request){
			"/api/gameConfig/publish": func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/login", http.StatusFound)
			},
			"/login": respondJSON(http.StatusOK, `<html>Log in</html>`),
		}))
		err := client.PublishGameConfig(context.Background(), "id-1", false)
		_ = requireCLIError(t, err, "Failed to publish the game config: the server responded with status 302")
		if len(*requests) != 1 {
			t.Errorf("got %d requests, want 1: the redirect must not be followed", len(*requests))
		}
	})
}
