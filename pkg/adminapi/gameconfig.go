/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package adminapi

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	clierrors "github.com/metaplay/cli/internal/errors"
)

// GameConfigEntry is a game config in an environment, as listed by the admin API. The
// timestamps and status are kept raw, so that a format change does not break listing.
type GameConfigEntry struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	IsActive         bool            `json:"isActive"`
	IsArchived       bool            `json:"isArchived"`
	BestEffortStatus json.RawMessage `json:"bestEffortStatus"`
	BuildStartedAt   json.RawMessage `json:"buildStartedAt"`
	PublishedAt      json.RawMessage `json:"publishedAt"`
}

// ListGameConfigs returns the game configs in the environment.
func (c *Client) ListGameConfigs(ctx context.Context, showArchived bool) ([]GameConfigEntry, error) {
	req := c.reader.R().SetContext(ctx)
	if showArchived {
		req.SetQueryParam("showArchived", "true")
	}
	resp, err := req.Get("/api/gameConfig")
	if err != nil {
		return nil, clierrors.Wrap(err, "Failed to list game configs")
	}
	if resp.IsError() {
		return nil, responseError("Failed to list game configs", resp)
	}
	var entries []GameConfigEntry
	if err := json.Unmarshal(resp.Body(), &entries); err != nil {
		return nil, clierrors.Wrap(err, "Failed to parse the list of game configs")
	}
	return entries, nil
}

// GameConfigUploadParams are the options of a game config archive upload.
type GameConfigUploadParams struct {
	Name                 string
	Description          string
	Publish              bool // Set the uploaded game config as the active one
	KickConnectedClients bool // Only used when publishing
}

// UploadGameConfig uploads a game config archive and returns the new game config's id. When
// params.Publish is set, the upload is also published. 'parentMustMatchActive' only affects
// partial builds, which carry a parent config id; an archive built from local sources has none.
func (c *Client) UploadGameConfig(ctx context.Context, archive []byte, params GameConfigUploadParams) (string, error) {
	query := url.Values{}
	query.Set("client", ClientName)
	query.Set("setAsActive", strconv.FormatBool(params.Publish))
	if params.Publish {
		query.Set("parentMustMatchActive", "true")
		query.Set("kickConnectedClients", strconv.FormatBool(params.KickConnectedClients))
	}
	if params.Name != "" {
		query.Set("name", params.Name)
	}
	if params.Description != "" {
		query.Set("description", params.Description)
	}

	action := "Failed to upload the game config"
	if params.Publish {
		action = "Failed to publish the game config"
	}

	resp, err := c.writer.R().
		SetContext(ctx).
		SetQueryParamsFromValues(query).
		SetHeader("Content-Type", "application/octet-stream").
		SetBody(archive).
		Post("/api/gameConfig")
	if err != nil {
		return "", clierrors.Wrap(err, action)
	}
	if resp.IsError() {
		return "", responseError(action, resp)
	}

	var body struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.Body(), &body); err != nil || body.ID == "" {
		return "", clierrors.Newf("%s: unexpected response from the server", action).
			WithDetails(strings.TrimSpace(resp.String()))
	}
	return body.ID, nil
}

// PublishGameConfigByID publishes a game config that is already in the environment.
func (c *Client) PublishGameConfigByID(ctx context.Context, id string, kickConnectedClients bool) error {
	resp, err := c.writer.R().
		SetContext(ctx).
		SetQueryParam("client", ClientName).
		SetQueryParam("kickConnectedClients", strconv.FormatBool(kickConnectedClients)).
		SetHeader("Content-Type", "application/json").
		SetBody(map[string]string{"id": id}).
		Post("/api/gameConfig/publish")
	if err != nil {
		return clierrors.Wrap(err, "Failed to publish the game config")
	}
	if resp.IsError() {
		return responseError("Failed to publish the game config", resp)
	}
	return nil
}

// ActiveGameConfigID is the id the admin API accepts for the active game config.
const ActiveGameConfigID = "$active"

// DownloadGameConfig downloads a game config archive. id is a game config id, or
// ActiveGameConfigID. Returns the archive and the id of the downloaded game config.
func (c *Client) DownloadGameConfig(ctx context.Context, id string) ([]byte, string, error) {
	resp, err := c.reader.R().
		SetContext(ctx).
		SetHeader("accept", "application/octet-stream").
		Get("/api/gameConfig/" + url.PathEscape(id) + "/download")
	if err != nil {
		return nil, "", clierrors.Wrap(err, "Failed to download the game config")
	}
	if resp.IsError() {
		return nil, "", responseError("Failed to download the game config", resp)
	}
	if len(resp.Body()) == 0 {
		return nil, "", clierrors.New("Failed to download the game config: the server responded with an empty archive")
	}
	return resp.Body(), resp.Header().Get("GameConfig-Id"), nil
}
