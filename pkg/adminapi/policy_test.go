/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package adminapi

import (
	"context"
	"net/http"
	"testing"
)

func TestFetchToolingPolicy(t *testing.T) {
	t.Run("policy", func(t *testing.T) {
		client, requests := newTestServer(t, respondJSON(http.StatusOK,
			`{"gameConfigPolicy":{"allowUpload":true,"allowPublish":false,"publishPromptText":"Production!"},"localizationPolicy":{"allowUpload":false,"allowPublish":true}}`))
		policy, err := client.FetchToolingPolicy(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		gameConfig := policy.GameConfig
		if gameConfig == nil || !gameConfig.AllowUpload || gameConfig.AllowPublish || gameConfig.PublishPromptText == nil || *gameConfig.PublishPromptText != "Production!" || gameConfig.FromUnityEditorPolicy {
			t.Errorf("got game config policy %+v", gameConfig)
		}
		localization := policy.Localization
		if localization == nil || localization.AllowUpload || !localization.AllowPublish || localization.PublishPromptText != nil {
			t.Errorf("got localization policy %+v", localization)
		}
		if got := (*requests)[0]; got.method != http.MethodGet || got.path != "/api/config/tooling" || got.authHeader != "Bearer test-token" {
			t.Errorf("unexpected request %+v", got)
		}
	})

	t.Run("field names in any case", func(t *testing.T) {
		client, _ := newTestServer(t, respondJSON(http.StatusOK,
			`{"GameConfigPolicy":{"AllowUpload":true,"AllowPublish":true,"PublishPromptText":null}}`))
		policy, err := client.FetchToolingPolicy(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		gameConfig := policy.GameConfig
		if gameConfig == nil || !gameConfig.AllowUpload || !gameConfig.AllowPublish || gameConfig.PublishPromptText != nil {
			t.Errorf("got game config policy %+v", gameConfig)
		}
		if policy.Localization != nil {
			t.Errorf("got localization policy %+v, want nil", policy.Localization)
		}
	})

	t.Run("error", func(t *testing.T) {
		client, _ := newTestServer(t, respondJSON(http.StatusUnauthorized, `{"error":{"message":"Not signed in"}}`))
		_, err := client.FetchToolingPolicy(context.Background())
		_ = requireCLIError(t, err, "Failed to fetch the game server's tooling policy: Not signed in")
	})
}

func TestFetchToolingPolicy_FallbackChain(t *testing.T) {
	const toolingBody = `{"$type":"Metaplay.Server.AdminApi.Controllers.ConfigController+ToolingConfig",
		"gameConfigPolicy":{"$type":"x","allowUpload":true,"allowPublish":false,"publishPromptText":null},
		"localizationPolicy":{"$type":"x","allowUpload":true,"allowPublish":true,"publishPromptText":null}}`
	const editorBody = `{"$type":"Metaplay.Server.AdminApi.Controllers.ConfigController+UnityEditorConfig",
		"gameConfigPolicy":{"$type":"x","allowUploadFromEditor":true,"allowPublishFromEditor":false,"publishPromptText":"Careful!"},
		"localizationPolicy":{"allowUploadFromEditor":false,"allowPublishFromEditor":true,"publishPromptText":null}}`

	t.Run("tooling policy", func(t *testing.T) {
		client, requests := newTestServer(t, respondByPath(map[string]func(http.ResponseWriter, *http.Request){
			"/api/config/tooling":     respondJSON(http.StatusOK, toolingBody),
			"/api/config/unityEditor": respondJSON(http.StatusOK, editorBody),
		}))
		policy, err := client.FetchToolingPolicy(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		gameConfig := policy.GameConfig
		if gameConfig == nil || !gameConfig.AllowUpload || gameConfig.AllowPublish || gameConfig.PublishPromptText != nil || gameConfig.FromUnityEditorPolicy {
			t.Fatalf("got game config policy %+v", gameConfig)
		}
		if len(*requests) != 1 {
			t.Errorf("got %d requests, want only the tooling one", len(*requests))
		}
	})

	t.Run("older server with the Unity editor policy", func(t *testing.T) {
		client, requests := newTestServer(t, respondByPath(map[string]func(http.ResponseWriter, *http.Request){
			"/api/config/unityEditor": respondJSON(http.StatusOK, editorBody),
		}))
		policy, err := client.FetchToolingPolicy(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		gameConfig := policy.GameConfig
		if gameConfig == nil || !gameConfig.AllowUpload || gameConfig.AllowPublish || gameConfig.PublishPromptText == nil || *gameConfig.PublishPromptText != "Careful!" || !gameConfig.FromUnityEditorPolicy {
			t.Fatalf("got game config policy %+v", gameConfig)
		}
		localization := policy.Localization
		if localization == nil || localization.AllowUpload || !localization.AllowPublish || localization.PublishPromptText != nil || !localization.FromUnityEditorPolicy {
			t.Fatalf("got localization policy %+v", localization)
		}
		if len(*requests) != 2 || (*requests)[0].path != "/api/config/tooling" || (*requests)[1].path != "/api/config/unityEditor" {
			t.Errorf("unexpected requests %+v", *requests)
		}
	})

	t.Run("no policy endpoints", func(t *testing.T) {
		client, requests := newTestServer(t, respondByPath(nil))
		policy, err := client.FetchToolingPolicy(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if policy == nil || policy.GameConfig != nil || policy.Localization != nil {
			t.Fatalf("got policy %+v, want one with nil members", policy)
		}
		if len(*requests) != 2 {
			t.Errorf("got %d requests, want 2", len(*requests))
		}
	})

	t.Run("Unity editor policy error", func(t *testing.T) {
		client, _ := newTestServer(t, respondByPath(map[string]func(http.ResponseWriter, *http.Request){
			"/api/config/unityEditor": respondJSON(http.StatusForbidden, `{"error":{"statusCode":403,"message":"No access"}}`),
		}))
		_, err := client.FetchToolingPolicy(context.Background())
		_ = requireCLIError(t, err, "Failed to fetch the game server's Unity editor policy: No access")
	})
}
