/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	clierrors "github.com/metaplay/cli/internal/errors"
)

// GameConfigUploadParams are the options of a game config upload.
type GameConfigUploadParams struct {
	Name                 string
	Description          string
	Publish              bool // Make the uploaded game config the active one
	KickConnectedClients bool // When publishing, disconnect the connected clients
}

// ListGameConfigs returns the game configs in the environment.
func (c *Client) ListGameConfigs(ctx context.Context, showArchived bool) ([]GameConfigOrLocalizationEntry, error) {
	req := c.http.Resty.R().SetContext(ctx).SetQueryParam("showArchived", strconv.FormatBool(showArchived))
	resp, err := send(req, http.MethodGet, "/api/gameConfig", "Failed to list game configs", responseError)
	if err != nil {
		return nil, err
	}
	return parseEntries(resp.Body(), "game configs")
}

// DownloadGameConfig downloads a game config's archive to filePath. id is a game config id, or
// ActiveGameConfigOrLocalizationID. Returns the id of the downloaded game config and the size of
// the archive.
func (c *Client) DownloadGameConfig(id, filePath string) (string, int64, error) {
	return c.downloadArchive("/api/gameConfig/"+url.PathEscape(id)+"/download", filePath, "GameConfig-Id", "Failed to download the game config", responseError)
}

// UploadGameConfig uploads a game config archive and returns the new game config's id. When
// params.Publish is set, the game config is also published; if the publish fails, the server
// removes the uploaded game config.
func (c *Client) UploadGameConfig(ctx context.Context, archive []byte, params GameConfigUploadParams) (string, error) {
	query := uploadQuery(params.Name, params.Description, params.Publish)
	action := "Failed to upload the game config"
	if params.Publish {
		action = "Failed to upload and publish the game config"
		// parentMustMatchActive is a compare-and-swap. An incremental build publishes only if its
		// parent is still the active game config. The CLI does no read-modify-write so skip the check.
		query.Set("parentMustMatchActive", "false")
		query.Set("kickConnectedClients", strconv.FormatBool(params.KickConnectedClients))
	}

	req := c.http.Resty.R().
		SetContext(ctx).
		SetQueryParamsFromValues(query).
		SetHeader("Content-Type", "application/octet-stream").
		SetBody(archive)
	resp, err := send(req, http.MethodPost, "/api/gameConfig", action, responseError)
	if err != nil {
		return "", err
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

// PublishGameConfig makes a game config that is already in the environment the active one.
func (c *Client) PublishGameConfig(ctx context.Context, id string, kickConnectedClients bool) error {
	req := c.http.Resty.R().
		SetContext(ctx).
		SetQueryParam("parentMustMatchActive", "false"). // See UploadGameConfig.
		SetQueryParam("kickConnectedClients", strconv.FormatBool(kickConnectedClients)).
		SetHeader("Content-Type", "application/json").
		SetBody(map[string]string{"id": id})
	_, err := send(req, http.MethodPost, "/api/gameConfig/publish", "Failed to publish the game config", responseError)
	return err
}

// ArchiveGameConfigs archives the game configs.
func (c *Client) ArchiveGameConfigs(ctx context.Context, ids []string) error {
	req := c.http.Resty.R().SetContext(ctx).SetHeader("Content-Type", "application/json").SetBody(ids)
	_, err := send(req, http.MethodPost, "/api/gameConfig/archive", "Failed to archive the game configs", responseError)
	return err
}

// UnarchiveGameConfig unarchives a game config. The server has no batch unarchive, so this
// edits the game config.
func (c *Client) UnarchiveGameConfig(ctx context.Context, id string) error {
	req := c.http.Resty.R().SetContext(ctx).SetHeader("Content-Type", "application/json").SetBody(map[string]bool{"isArchived": false})
	_, err := send(req, http.MethodPost, "/api/gameConfig/"+url.PathEscape(id), "Failed to unarchive game config "+id, responseError)
	return err
}

// DeleteGameConfig deletes a game config.
func (c *Client) DeleteGameConfig(ctx context.Context, id string) error {
	_, err := send(c.http.Resty.R().SetContext(ctx), http.MethodDelete, "/api/gameConfig/"+url.PathEscape(id), "Failed to delete game config "+id, responseError)
	return err
}
