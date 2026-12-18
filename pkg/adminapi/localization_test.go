/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package adminapi

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestListLocalizations(t *testing.T) {
	client, requests := newTestServer(t, respondJSON(http.StatusOK, `[{"id":"a"}]`))
	entries, err := client.ListLocalizations(context.Background(), false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	req := (*requests)[0]
	if req.method != http.MethodGet || req.path != "/api/localizations" || req.query.Get("showArchived") != "false" {
		t.Errorf("got %s %s?%s", req.method, req.path, req.query.Encode())
	}
	if len(entries) != 1 || entries[0].ID != "a" {
		t.Errorf("got entries %+v", entries)
	}
}

func TestUploadLocalization(t *testing.T) {
	// Older game servers respond with the bare id.
	for _, body := range []string{`{"id":"loc-id"}`, `"loc-id"`} {
		t.Run("response "+body, func(t *testing.T) {
			client, requests := newTestServer(t, respondJSON(http.StatusOK, body))
			id, err := client.UploadLocalization(context.Background(), []byte("archive"), LocalizationUploadParams{Publish: true})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if id != "loc-id" {
				t.Errorf("got id %q", id)
			}
			req := (*requests)[0]
			if req.method != http.MethodPost || req.path != "/api/localizations" || string(req.body) != "archive" || req.query.Get("setAsActive") != "true" {
				t.Errorf("got %s %s?%s %q", req.method, req.path, req.query.Encode(), req.body)
			}
		})
	}
}

func TestPublishLocalization(t *testing.T) {
	client, requests := newTestServer(t, respondJSON(http.StatusOK, ``))
	if err := client.PublishLocalization(context.Background(), "id-1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	req := (*requests)[0]
	if req.method != http.MethodPost || req.path != "/api/localization/publish" || string(req.body) != `{"id":"id-1"}` {
		t.Errorf("got %s %s %q", req.method, req.path, req.body)
	}
}

func TestDownloadLocalization(t *testing.T) {
	client, requests := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Localization-Id", "the-id")
		_, _ = w.Write([]byte("archive"))
	})
	filePath := filepath.Join(t.TempDir(), "Localizations.mpa")
	id, size, err := client.DownloadLocalization(ActiveGameConfigOrLocalizationID, filePath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	archive, _ := os.ReadFile(filePath)
	if string(archive) != "archive" || size != int64(len("archive")) || id != "the-id" {
		t.Errorf("got archive %q, size %d, id %q", archive, size, id)
	}
	if got := (*requests)[0].path; got != "/api/localization/$active/download" {
		t.Errorf("got path %q", got)
	}
}

func TestArchiveLocalizations(t *testing.T) {
	client, requests := newTestServer(t, respondJSON(http.StatusOK, ``))
	if err := client.ArchiveLocalizations(context.Background(), []string{"a", "b"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(*requests) != 1 {
		t.Fatalf("got %d requests, want 1", len(*requests))
	}
	req := (*requests)[0]
	if req.method != http.MethodPost || req.path != "/api/localization/archive" || string(req.body) != `["a","b"]` {
		t.Errorf("got %s %s %q", req.method, req.path, req.body)
	}
}

func TestLocalizationNotFound(t *testing.T) {
	bare404 := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) }
	hello := func(localization bool) func(w http.ResponseWriter, r *http.Request) {
		return respondJSON(http.StatusOK, fmt.Sprintf(`{"featureFlags":{"localization":%t}}`, localization))
	}
	list := func(client *Client) error {
		_, err := client.ListLocalizations(context.Background(), false)
		return err
	}
	download := func(client *Client) error {
		_, _, err := client.DownloadLocalization("id-1", filepath.Join(t.TempDir(), "Localizations.mpa"))
		return err
	}

	tests := []struct {
		name        string
		call        func(client *Client) error
		route       func(w http.ResponseWriter, r *http.Request)
		hello       func(w http.ResponseWriter, r *http.Request) // nil for no /api/hello
		wantMessage string
	}{
		{"localizations disabled", list, bare404, hello(false), "Failed to list localizations: localizations are not enabled in the game server"},
		{"localizations enabled", list, bare404, hello(true), "Failed to list localizations: the server responded with status 404"},
		{"download missing from the game server", download, bare404, hello(true), "the Metaplay SDK version of the game server does not support downloading localizations"},
		{"download, hello fails", download, bare404, nil, "Failed to download the localization: the server responded with status 404"},
		{"download of a missing item", download, respondJSON(http.StatusNotFound, `{"error":{"message":"Localization not found."}}`), hello(true), "Failed to download the localization: Localization not found."},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handlers := map[string]func(w http.ResponseWriter, r *http.Request){
				"/api/localizations":              test.route,
				"/api/localization/id-1/download": test.route,
			}
			if test.hello != nil {
				handlers["/api/hello"] = test.hello
			}
			client, _ := newTestServer(t, respondByPath(handlers))
			_ = requireCLIError(t, test.call(client), test.wantMessage)
		})
	}
}
