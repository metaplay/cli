/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package adminapi

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestListGameConfigs(t *testing.T) {
	client, requests := newTestServer(t, respondJSON(http.StatusOK, `[{"id":"a"}]`))
	entries, err := client.ListGameConfigs(context.Background(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	req := (*requests)[0]
	if req.method != http.MethodGet || req.path != "/api/gameConfig" || req.query.Get("showArchived") != "true" {
		t.Errorf("got %s %s?%s", req.method, req.path, req.query.Encode())
	}
	if len(entries) != 1 || entries[0].ID != "a" {
		t.Errorf("got entries %+v", entries)
	}
}

func TestUploadGameConfig(t *testing.T) {
	t.Run("publish", func(t *testing.T) {
		client, requests := newTestServer(t, respondJSON(http.StatusOK, `{"id":"new-id"}`))
		id, err := client.UploadGameConfig(context.Background(), []byte("archive"), GameConfigUploadParams{
			Name: "Summer", Description: "Balance", Publish: true, KickConnectedClients: true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if id != "new-id" {
			t.Errorf("got id %q", id)
		}
		req := (*requests)[0]
		if req.method != http.MethodPost || req.path != "/api/gameConfig" || req.contentType != "application/octet-stream" || string(req.body) != "archive" {
			t.Errorf("got %s %s %s %q", req.method, req.path, req.contentType, req.body)
		}
		want := map[string]string{"client": clientName, "setAsActive": "true", "parentMustMatchActive": "false", "kickConnectedClients": "true", "name": "Summer", "description": "Balance"}
		for key, value := range want {
			if got := req.query.Get(key); got != value {
				t.Errorf("query %s = %q, want %q", key, got, value)
			}
		}
	})

	// The server defaults setAsActive to true, so a plain upload must send false.
	t.Run("upload only", func(t *testing.T) {
		client, requests := newTestServer(t, respondJSON(http.StatusOK, `{"id":"new-id"}`))
		if _, err := client.UploadGameConfig(context.Background(), []byte("archive"), GameConfigUploadParams{}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		query := (*requests)[0].query
		if query.Get("setAsActive") != "false" {
			t.Errorf("got query %q", query.Encode())
		}
	})

	t.Run("unexpected response", func(t *testing.T) {
		client, _ := newTestServer(t, respondJSON(http.StatusOK, `{}`))
		_, err := client.UploadGameConfig(context.Background(), []byte("archive"), GameConfigUploadParams{Publish: true})
		_ = requireCLIError(t, err, "Failed to upload and publish the game config: unexpected response")
	})
}

func TestPublishGameConfig(t *testing.T) {
	client, requests := newTestServer(t, respondJSON(http.StatusOK, ``))
	if err := client.PublishGameConfig(context.Background(), "id-1", true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	req := (*requests)[0]
	if req.method != http.MethodPost || req.path != "/api/gameConfig/publish" || string(req.body) != `{"id":"id-1"}` {
		t.Errorf("got %s %s %q", req.method, req.path, req.body)
	}
	if req.query.Get("kickConnectedClients") != "true" || req.query.Get("parentMustMatchActive") != "false" || req.query.Has("client") {
		t.Errorf("got query %q", req.query.Encode())
	}
}

func TestDownloadGameConfig(t *testing.T) {
	t.Run("active", func(t *testing.T) {
		client, requests := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("GameConfig-Id", "the-id")
			_, _ = w.Write([]byte("archive"))
		})
		filePath := filepath.Join(t.TempDir(), "StaticGameConfig.mpa")
		id, size, err := client.DownloadGameConfig(ActiveGameConfigOrLocalizationID, filePath)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		archive, _ := os.ReadFile(filePath)
		if string(archive) != "archive" || size != int64(len("archive")) || id != "the-id" {
			t.Errorf("got archive %q, size %d, id %q", archive, size, id)
		}
		if got := (*requests)[0].path; got != "/api/gameConfig/$active/download" {
			t.Errorf("got path %q", got)
		}
	})

	t.Run("empty archive", func(t *testing.T) {
		client, _ := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {})
		filePath := filepath.Join(t.TempDir(), "StaticGameConfig.mpa")
		_, _, err := client.DownloadGameConfig("id-1", filePath)
		_ = requireCLIError(t, err, "empty archive")
		if _, err := os.Stat(filePath); !os.IsNotExist(err) {
			t.Errorf("expected the empty file to be removed, got %v", err)
		}
	})
}

func TestUnarchiveGameConfig(t *testing.T) {
	client, requests := newTestServer(t, respondJSON(http.StatusOK, ``))
	if err := client.UnarchiveGameConfig(context.Background(), "a"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	req := (*requests)[0]
	if req.method != http.MethodPost || req.path != "/api/gameConfig/a" || string(req.body) != `{"isArchived":false}` {
		t.Errorf("got %s %s %q", req.method, req.path, req.body)
	}
}
