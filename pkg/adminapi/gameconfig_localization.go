/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package adminapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/go-resty/resty/v2"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/metahttp"
)

// ActiveGameConfigOrLocalizationID is the id the admin API accepts for the active game config or
// localization.
const ActiveGameConfigOrLocalizationID = "$active"

// GameConfigOrLocalizationEntry is a game config or localization in an environment, as listed
// by the admin API.
type GameConfigOrLocalizationEntry struct {
	Raw json.RawMessage `json:"-"` // The entry as the server sent it

	ID                    string                 `json:"id"`
	Name                  string                 `json:"name"`
	Description           string                 `json:"description"`
	Source                string                 `json:"source"`
	IsActive              bool                   `json:"isActive"`
	IsArchived            bool                   `json:"isArchived"`
	BestEffortStatus      string                 `json:"bestEffortStatus"`
	BuildStartedAt        time.Time              `json:"buildStartedAt"`
	PublishedAt           *time.Time             `json:"publishedAt"`
	UnpublishedAt         *time.Time             `json:"unpublishedAt"`
	PublishBlockingErrors []PublishBlockingError `json:"publishBlockingErrors"`
}

// PublishBlockingError is an error that blocks publishing a game config or localization.
type PublishBlockingError struct {
	ErrorType     string `json:"errorType"`
	Message       string `json:"message,omitempty"`
	FullException string `json:"fullException,omitempty"`
}

// send sends the request. If the server responds with an error, returns the error that
// onError makes of the response.
func send(req *resty.Request, method, path, action string, onError func(action string, resp *resty.Response) error) (*resty.Response, error) {
	resp, err := req.Execute(method, path)
	if err != nil {
		return nil, clierrors.Wrap(err, action)
	}
	if !resp.IsSuccess() {
		return nil, onError(action, resp)
	}
	return resp, nil
}

// parseEntries parses a list response. plural names the entries in the error, eg,
// "game configs".
func parseEntries(body []byte, plural string) ([]GameConfigOrLocalizationEntry, error) {
	var raws []json.RawMessage
	if err := json.Unmarshal(body, &raws); err != nil {
		return nil, clierrors.Wrapf(err, "Failed to parse the list of %s", plural)
	}
	entries := make([]GameConfigOrLocalizationEntry, len(raws))
	for ndx, raw := range raws {
		if err := json.Unmarshal(raw, &entries[ndx]); err != nil {
			return nil, clierrors.Wrapf(err, "Failed to parse the list of %s", plural)
		}
		entries[ndx].Raw = raw
	}
	return entries, nil
}

// uploadQuery returns the query parameters that game config and localization uploads share.
func uploadQuery(name, description string, publish bool) url.Values {
	query := url.Values{}
	query.Set("client", clientName)
	// The server defaults setAsActive to true.
	query.Set("setAsActive", strconv.FormatBool(publish))
	if name != "" {
		query.Set("name", name)
	}
	if description != "" {
		query.Set("description", description)
	}
	return query
}

// downloadArchive downloads the archive at path to filePath. Returns the id of the downloaded item
// from the header idHeader, and the size of the archive.
func (c *Client) downloadArchive(path, filePath, idHeader, action string, onError func(action string, resp *resty.Response) error) (string, int64, error) {
	resp, err := metahttp.Download(c.http, path, filePath, nil)
	if err != nil {
		return "", 0, clierrors.Wrap(err, action)
	}
	if resp.StatusCode() != http.StatusOK {
		return "", 0, onError(action, resp)
	}
	info, err := os.Stat(filePath)
	if err != nil {
		return "", 0, clierrors.Wrap(err, action)
	}
	if info.Size() == 0 {
		_ = os.Remove(filePath)
		return "", 0, clierrors.Newf("%s: the server responded with an empty archive", action)
	}
	return resp.Header().Get(idHeader), info.Size(), nil
}
