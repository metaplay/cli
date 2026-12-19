/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-resty/resty/v2"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/rs/zerolog/log"
)

// LocalizationUploadParams are the options of a localization upload.
type LocalizationUploadParams struct {
	Name        string
	Description string
	Publish     bool // Make the uploaded localization the active one
}

// ListLocalizations returns the localizations in the environment.
func (c *Client) ListLocalizations(ctx context.Context, showArchived bool) ([]GameConfigOrLocalizationEntry, error) {
	req := c.http.Resty.R().SetContext(ctx).SetQueryParam("showArchived", strconv.FormatBool(showArchived))
	resp, err := send(req, http.MethodGet, "/api/localizations", "Failed to list localizations", c.localizationError)
	if err != nil {
		return nil, err
	}
	return parseEntries(resp.Body(), "localizations")
}

// DownloadLocalization downloads a localization's archive to filePath. id is a localization id, or
// ActiveGameConfigOrLocalizationID. Returns the id of the downloaded localization and the size of
// the archive.
func (c *Client) DownloadLocalization(id, filePath string) (string, int64, error) {
	return c.downloadArchive("/api/localization/"+url.PathEscape(id)+"/download", filePath, "Localization-Id", "Failed to download the localization", c.localizationDownloadError)
}

// UploadLocalization uploads a localization archive and returns the new localization's id.
// When params.Publish is set, the localization is also published; if the publish fails, the
// server removes the uploaded localization.
func (c *Client) UploadLocalization(ctx context.Context, archive []byte, params LocalizationUploadParams) (string, error) {
	action := "Failed to upload the localization"
	if params.Publish {
		action = "Failed to upload and publish the localization"
	}

	req := c.http.Resty.R().
		SetContext(ctx).
		SetQueryParamsFromValues(uploadQuery(params.Name, params.Description, params.Publish)).
		SetHeader("Content-Type", "application/octet-stream").
		SetBody(archive)
	resp, err := send(req, http.MethodPost, "/api/localizations", action, c.localizationError)
	if err != nil {
		return "", err
	}

	id := parseUploadedLocalizationID(resp.Body())
	if id == "" {
		return "", clierrors.Newf("%s: unexpected response from the server", action).
			WithDetails(strings.TrimSpace(resp.String()))
	}
	return id, nil
}

// parseUploadedLocalizationID returns the id from an upload response: {"id":"..."}, or the
// bare id string that older game servers respond with. Returns "" if there is none.
func parseUploadedLocalizationID(body []byte) string {
	var object struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &object); err == nil {
		return object.ID
	}
	var id string
	if err := json.Unmarshal(body, &id); err == nil {
		return id
	}
	return ""
}

// PublishLocalization makes a localization that is already in the environment the active one.
func (c *Client) PublishLocalization(ctx context.Context, id string) error {
	req := c.http.Resty.R().
		SetContext(ctx).
		SetHeader("Content-Type", "application/json").
		SetBody(map[string]string{"id": id})
	_, err := send(req, http.MethodPost, "/api/localization/publish", "Failed to publish the localization", c.localizationError)
	return err
}

// ArchiveLocalizations archives the localizations.
func (c *Client) ArchiveLocalizations(ctx context.Context, ids []string) error {
	req := c.http.Resty.R().SetContext(ctx).SetHeader("Content-Type", "application/json").SetBody(ids)
	_, err := send(req, http.MethodPost, "/api/localization/archive", "Failed to archive the localizations", c.localizationError)
	return err
}

// UnarchiveLocalization unarchives a localization. The server has no batch unarchive, so this
// edits the localization.
func (c *Client) UnarchiveLocalization(ctx context.Context, id string) error {
	req := c.http.Resty.R().SetContext(ctx).SetHeader("Content-Type", "application/json").SetBody(map[string]bool{"isArchived": false})
	_, err := send(req, http.MethodPost, "/api/localization/"+url.PathEscape(id), "Failed to unarchive localization "+id, c.localizationError)
	return err
}

// DeleteLocalization deletes a localization.
func (c *Client) DeleteLocalization(ctx context.Context, id string) error {
	_, err := send(c.http.Resty.R().SetContext(ctx), http.MethodDelete, "/api/localization/"+url.PathEscape(id), "Failed to delete localization "+id, c.localizationError)
	return err
}

// localizationError returns the error for a failed localization request. A game server that
// has localizations disabled has no localization routes, so after a 404 for a missing route,
// this asks the game server whether localizations are enabled.
func (c *Client) localizationError(action string, resp *resty.Response) error {
	if !isMissingRoute(resp) {
		return responseError(action, resp)
	}
	enabled, err := c.localizationsEnabled(resp.Request.Context())
	if err != nil {
		log.Debug().Msgf("Failed to check whether localizations are enabled in the game server: %v", err)
		return responseError(action, resp)
	}
	if !enabled {
		return clierrors.Newf("%s: localizations are not enabled in the game server", action)
	}
	return responseError(action, resp)
}

// localizationDownloadError is localizationError for downloads, which older game servers do
// not have a route for even when localizations are enabled.
func (c *Client) localizationDownloadError(action string, resp *resty.Response) error {
	if !isMissingRoute(resp) {
		return responseError(action, resp)
	}
	enabled, err := c.localizationsEnabled(resp.Request.Context())
	if err != nil {
		log.Debug().Msgf("Failed to check whether localizations are enabled in the game server: %v", err)
		return responseError(action, resp)
	}
	if !enabled {
		return clierrors.Newf("%s: localizations are not enabled in the game server", action)
	}
	return clierrors.Newf("%s: the Metaplay SDK version of the game server does not support downloading localizations", action)
}

// isMissingRoute returns true for a 404 without the error body that the server's own code
// responds with, which means that there is no route for the request.
func isMissingRoute(resp *resty.Response) bool {
	if resp.StatusCode() != http.StatusNotFound {
		return false
	}
	_, hasErrorBody := parseErrorBody(resp)
	return !hasErrorBody
}

// localizationsEnabled asks the game server whether localizations are enabled.
func (c *Client) localizationsEnabled(ctx context.Context) (bool, error) {
	resp, err := c.http.Resty.R().SetContext(ctx).Get("/api/hello")
	if err != nil {
		return false, err
	}
	if !resp.IsSuccess() {
		return false, fmt.Errorf("the server responded with status %d", resp.StatusCode())
	}
	var hello struct {
		FeatureFlags struct {
			Localization *bool `json:"localization"`
		} `json:"featureFlags"`
	}
	if err := json.Unmarshal(resp.Body(), &hello); err != nil {
		return false, err
	}
	if hello.FeatureFlags.Localization == nil {
		return false, errors.New("the server does not report whether localizations are enabled")
	}
	return *hello.FeatureFlags.Localization, nil
}
