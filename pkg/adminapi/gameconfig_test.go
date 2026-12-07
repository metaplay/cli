/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestListGameConfigs(t *testing.T) {
	client, requests := newTestServer(t, respondJSON(http.StatusOK, `[
		{"id":"aaa","name":"First","description":"d","isActive":true,"isArchived":false,"bestEffortStatus":"Success","buildStartedAt":"2026-01-02T03:04:05Z","publishedAt":"2026-01-02T04:00:00.123Z"},
		{"Id":"bbb","IsArchived":true,"BestEffortStatus":"Failed","BuildStartedAt":null,"extraField":{"x":1}},
		{"id":"ccc","bestEffortStatus":3,"publishedAt":"not a time"}
	]`))

	entries, err := client.ListGameConfigs(context.Background(), false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := (*requests)[0]; got.method != http.MethodGet || got.path != "/api/gameConfig" || got.query.Has("showArchived") {
		t.Errorf("unexpected request %+v", got)
	}
	if len(entries) != 3 || entries[0].ID != "aaa" || !entries[0].IsActive || entries[1].ID != "bbb" || !entries[1].IsArchived {
		t.Fatalf("unexpected entries %+v", entries)
	}

	// --show-archived adds the query parameter.
	if _, err := client.ListGameConfigs(context.Background(), true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := (*requests)[1].query.Get("showArchived"); got != "true" {
		t.Errorf("showArchived = %q, want 'true'", got)
	}
}

func TestUploadGameConfig(t *testing.T) {
	archive := []byte{0x00, 0x01, 0xfe, 0xff, 'M', 'P', 'A'}

	t.Run("upload", func(t *testing.T) {
		client, requests := newTestServer(t, respondJSON(http.StatusOK, `{"id":"new-id"}`))
		id, err := client.UploadGameConfig(context.Background(), archive, GameConfigUploadParams{
			Name:        "Summer & sun",
			Description: "a=b?c",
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
		client, requests := newTestServer(t, respondJSON(http.StatusOK, `{"Id":"new-id"}`))
		id, err := client.UploadGameConfig(context.Background(), archive, GameConfigUploadParams{Publish: true, KickConnectedClients: true})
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
		client, requests := newTestServer(t, respondJSON(http.StatusInternalServerError, `{"error":{"message":"Build failed","details":"Sheet X"}}`))
		_, err := client.UploadGameConfig(context.Background(), archive, GameConfigUploadParams{Publish: true})
		cliErr := requireCLIError(t, err, "Failed to publish the game config: Build failed")
		if len(cliErr.Details) != 1 || cliErr.Details[0] != "Sheet X" {
			t.Errorf("got details %q", cliErr.Details)
		}
		if len(*requests) != 1 {
			t.Errorf("got %d requests, want 1", len(*requests))
		}
	})

	t.Run("response without id", func(t *testing.T) {
		client, _ := newTestServer(t, respondJSON(http.StatusOK, `{}`))
		_, err := client.UploadGameConfig(context.Background(), archive, GameConfigUploadParams{})
		_ = requireCLIError(t, err, "unexpected response")
	})
}

func TestPublishGameConfigByID(t *testing.T) {
	client, requests := newTestServer(t, respondJSON(http.StatusOK, ``))
	if err := client.PublishGameConfigByID(context.Background(), "cfg-1", false); err != nil {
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
	client, requests := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("GameConfig-Id", "active-id")
		_, _ = w.Write(archive)
	})

	got, id, err := client.DownloadGameConfig(context.Background(), ActiveGameConfigID)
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
	if _, _, err := client.DownloadGameConfig(context.Background(), "a/b c"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if path := (*requests)[1].path; path != "/api/gameConfig/a%2Fb%20c/download" {
		t.Errorf("unexpected path %q", path)
	}

	t.Run("empty body", func(t *testing.T) {
		client, _ := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		_, _, err := client.DownloadGameConfig(context.Background(), "empty")
		_ = requireCLIError(t, err, "empty archive")
	})

	t.Run("not found", func(t *testing.T) {
		client, _ := newTestServer(t, respondJSON(http.StatusNotFound, `{"error":{"message":"No such config"}}`))
		_, _, err := client.DownloadGameConfig(context.Background(), "missing")
		_ = requireCLIError(t, err, "No such config")
	})
}

func TestPublishGameConfig_ServerPolicyRefusal(t *testing.T) {
	const refusal = `{"$type":"x","error":{"statusCode":403,"message":"Publishing game configs from tools is disabled","details":"Set Tooling:AllowGameConfigPublish to allow it"}}`

	t.Run("upload and publish", func(t *testing.T) {
		client, requests := newTestServer(t, respondJSON(http.StatusForbidden, refusal))
		_, err := client.UploadGameConfig(context.Background(), []byte("archive"), GameConfigUploadParams{Publish: true})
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
		client, _ := newTestServer(t, respondJSON(http.StatusForbidden, refusal))
		err := client.PublishGameConfigByID(context.Background(), "cfg-1", false)
		cliErr := requireCLIError(t, err, "Publishing game configs from tools is disabled")
		if len(cliErr.Details) != 1 {
			t.Errorf("got details %q", cliErr.Details)
		}
	})
}
