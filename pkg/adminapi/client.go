/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

// Package adminapi is a client for the admin API of a game server.
package adminapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-resty/resty/v2"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/metahttp"
)

// ClientName is the value of the 'client' query parameter in uploads and publishes. A request
// that names its client is subject to the server's tooling policy.
const ClientName = "metaplay-cli"

// Client makes requests to the admin API of one game server.
type Client struct {
	// Client for reads, which retries transient failures.
	reader *resty.Client
	// Client for uploads and publishes, which does not retry: a request that failed with a
	// server error may still have taken effect, and repeating a publish is not harmless.
	writer *resty.Client
}

// NewClient returns a client for the admin API at baseURL, eg, 'https://<host>'. Request paths
// start with '/api/'.
func NewClient(tokenSet *auth.TokenSet, baseURL string) *Client {
	reader := metahttp.NewJSONClient(tokenSet, baseURL).Resty
	writer := metahttp.NewJSONClient(tokenSet, baseURL).Resty.SetRetryCount(0)
	// Share the connections, so that a write after a read needs no second handshake.
	writer.SetTransport(reader.GetClient().Transport)
	return &Client{reader: reader, writer: writer}
}

// responseError returns an error for a failed admin API response. The server reports errors
// as {"error":{"message":"...","details":"..."}}; other bodies are shown as they are.
func responseError(action string, resp *resty.Response) error {
	var body struct {
		Error struct {
			Message string `json:"message"`
			Details string `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(resp.Body(), &body); err == nil && body.Error.Message != "" {
		cliErr := clierrors.Newf("%s: %s", action, body.Error.Message)
		if body.Error.Details != "" {
			cliErr = cliErr.WithDetails(body.Error.Details)
		}
		return cliErr
	}

	cliErr := clierrors.Newf("%s: the server responded with status %d", action, resp.StatusCode())
	if text := strings.TrimSpace(resp.String()); text != "" {
		const maxLength = 1000
		if len(text) > maxLength {
			text = text[:maxLength] + "..."
		}
		cliErr = cliErr.WithDetails(text)
	}
	switch resp.StatusCode() {
	case http.StatusUnauthorized, http.StatusForbidden:
		cliErr = cliErr.WithSuggestion("Check that you have the permissions for this operation in the environment")
	}
	return cliErr
}
