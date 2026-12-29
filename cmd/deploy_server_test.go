/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/envapi"
)

// Crossing chart v0.8.0 in either direction uninstalls the existing release
// first. A local chart is taken for a recent one, and an existing version that
// does not parse for the old operator.
func TestMustUninstallExistingRelease(t *testing.T) {
	tests := []struct {
		name      string
		existing  string
		new       string
		uninstall bool
		wantErr   bool
	}{
		{"recent over recent", "0.9.0", "0.10.0", false, false},
		{"old over old", "0.7.2", "0.7.3", false, false},
		{"recent over old", "0.7.2", "0.8.0", true, false},
		{"old over recent", "0.8.0", "0.7.2", true, false},
		{"local over recent", "0.10.0", "local", false, false},
		{"local over old", "0.7.2", "local", true, false},
		{"recent over an existing version that does not parse", "unknown", "0.10.0", true, false},
		{"local over an existing version that does not parse", "unknown", "local", true, false},
		{"a new version that does not parse", "0.10.0", "unknown", false, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			uninstall, err := mustUninstallExistingRelease(test.existing, test.new)
			if test.wantErr {
				if err == nil {
					t.Fatalf("expected an error for new version %q", test.new)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if uninstall != test.uninstall {
				t.Errorf("uninstall = %v, want %v", uninstall, test.uninstall)
			}
		})
	}
}

// TestDeployImageGone checks the error for an image that is not found when the deploy reads it. An
// image from the CLI's own list was there a moment ago, so checking its name is no help.
func TestDeployImageGone(t *testing.T) {
	const inspectOK = `{"Id":"sha256:abc","Created":"2026-06-01T15:30:00Z","Config":{"Labels":{` +
		`"io.metaplay.project_id":"game","io.metaplay.sdk_version":"36.0.0",` +
		`"io.metaplay.commit_id":"1a27c25","io.metaplay.build_number":"1"}}}`

	tests := []struct {
		name           string
		fromList       bool
		inspectStatus  int
		wantMessage    string
		wantSuggestion string
	}{
		{
			name:           "listed, then gone",
			fromList:       true,
			inspectStatus:  http.StatusNotFound,
			wantMessage:    "Local image 'game:1' was listed, but no longer exists: it was removed or re-tagged in the meantime",
			wantSuggestion: "Run the command again to select from the images that exist now",
		},
		{
			name:           "typed, not found",
			inspectStatus:  http.StatusNotFound,
			wantMessage:    "Local image 'game:1' not found",
			wantSuggestion: "Check the image name, or build the image first with 'metaplay build image'",
		},
		{
			name:          "listed, inspect fails otherwise",
			fromList:      true,
			inspectStatus: http.StatusInternalServerError,
			wantMessage:   "Failed to inspect local image 'game:1'",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The image can be inspected by ID while listing, but not by its tag afterwards.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("API-Version", "1.47")
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/_ping"):
					_, _ = w.Write([]byte("OK"))
				case strings.HasSuffix(r.URL.Path, "/images/json"):
					_, _ = w.Write([]byte(`[{"Id":"sha256:abc","RepoTags":["game:1"]}]`))
				case strings.HasSuffix(r.URL.Path, "/images/sha256:abc/json"):
					_, _ = w.Write([]byte(inspectOK))
				default:
					w.WriteHeader(tt.inspectStatus)
					_, _ = w.Write([]byte(`{"message":"inspect failed"}`))
				}
			}))
			t.Cleanup(server.Close)
			t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(server.URL, "http://"))
			t.Setenv("DOCKER_API_VERSION", "")
			t.Setenv("DOCKER_TLS_VERIFY", "")
			t.Setenv("DOCKER_CERT_PATH", "")

			o := deployGameServerOpts{argImageNameTag: "game:1"}
			if tt.fromList {
				o.argImageNameTag = "latest-local"
				if err := o.resolveLatestLocalImage(context.Background(), "game"); err != nil {
					t.Fatal(err)
				}
			}

			// The deploy reads the image first for its metadata, then to push it.
			_, _, resolveErr := o.resolveDeployImage(context.Background(), nil)
			_, pushErr := pushDockerImage(context.Background(), &tui.TaskOutput{}, o.argImageNameTag, &envapi.EnvironmentImageRepository{})
			for step, err := range map[string]error{"resolve": resolveErr, "push": o.explainImageError(pushErr)} {
				cliErr, ok := errors.AsType[*clierrors.CLIError](err)
				if !ok {
					t.Fatalf("%s: error = %v, want a CLIError", step, err)
				}
				if cliErr.Message != tt.wantMessage {
					t.Errorf("%s: message = %q, want %q", step, cliErr.Message, tt.wantMessage)
				}
				if cliErr.Suggestion != tt.wantSuggestion {
					t.Errorf("%s: suggestion = %q, want %q", step, cliErr.Suggestion, tt.wantSuggestion)
				}
			}
		})
	}
}
