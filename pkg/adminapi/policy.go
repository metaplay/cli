/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package adminapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/rs/zerolog/log"
)

// ResourcePolicy is the game server's policy on what tools may do to one kind of resource.
type ResourcePolicy struct {
	AllowUpload       bool    `json:"allowUpload"`
	AllowPublish      bool    `json:"allowPublish"`
	PublishPromptText *string `json:"publishPromptText"`

	// Set when the policy is the Unity editor policy of a server from before the tooling
	// policy. Such a server enforces it only on uploads from the editor, so the caller must
	// apply it itself.
	FromUnityEditorPolicy bool `json:"-"`
}

// ToolingPolicy is the game server's policy on what tools may do. A nil member means that the
// server reports no policy for that resource.
type ToolingPolicy struct {
	GameConfig   *ResourcePolicy `json:"gameConfigPolicy"`
	Localization *ResourcePolicy `json:"localizationPolicy"`
}

// The policy for the Unity editor, which servers from before the tooling policy report.
type unityEditorPolicy struct {
	GameConfig   *unityEditorResourcePolicy `json:"gameConfigPolicy"`
	Localization *unityEditorResourcePolicy `json:"localizationPolicy"`
}

type unityEditorResourcePolicy struct {
	AllowUploadFromEditor  bool    `json:"allowUploadFromEditor"`
	AllowPublishFromEditor bool    `json:"allowPublishFromEditor"`
	PublishPromptText      *string `json:"publishPromptText"`
}

func (p *unityEditorResourcePolicy) toResourcePolicy() *ResourcePolicy {
	if p == nil {
		return nil
	}
	return &ResourcePolicy{
		AllowUpload:           p.AllowUploadFromEditor,
		AllowPublish:          p.AllowPublishFromEditor,
		PublishPromptText:     p.PublishPromptText,
		FromUnityEditorPolicy: true,
	}
}

// FetchToolingPolicy returns the server's policy for tools. Servers from before the tooling
// policy (api/config/tooling) report the Unity editor policy (api/config/unityEditor) instead,
// which is used in its place. A server with neither gives a policy with nil members.
func (c *Client) FetchToolingPolicy(ctx context.Context) (*ToolingPolicy, error) {
	var tooling ToolingPolicy
	found, err := c.fetchPolicyEndpoint(ctx, "/api/config/tooling", "tooling policy", &tooling)
	if err != nil {
		return nil, err
	}
	if found {
		return &tooling, nil
	}

	log.Debug().Msg("The game server has no tooling policy (older SDK version); using its Unity editor policy")
	var editor unityEditorPolicy
	found, err = c.fetchPolicyEndpoint(ctx, "/api/config/unityEditor", "Unity editor policy", &editor)
	if err != nil {
		return nil, err
	}
	if !found {
		log.Debug().Msg("The game server has no Unity editor policy either")
	}
	return &ToolingPolicy{
		GameConfig:   editor.GameConfig.toResourcePolicy(),
		Localization: editor.Localization.toResourcePolicy(),
	}, nil
}

// fetchPolicyEndpoint fetches a policy endpoint into result. Returns false if the server does
// not have the endpoint (404).
func (c *Client) fetchPolicyEndpoint(ctx context.Context, path string, policyName string, result any) (bool, error) {
	action := fmt.Sprintf("Failed to fetch the game server's %s", policyName)
	resp, err := c.reader.R().SetContext(ctx).Get(path)
	if err != nil {
		return false, clierrors.Wrap(err, action)
	}
	if resp.StatusCode() == http.StatusNotFound {
		return false, nil
	}
	if resp.IsError() {
		return false, responseError(action, resp)
	}
	if err := json.Unmarshal(resp.Body(), result); err != nil {
		return false, clierrors.Wrapf(err, "Failed to parse the game server's %s", policyName)
	}
	return true, nil
}
