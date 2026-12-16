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

// clientName is the value of the 'client' query parameter in uploads. It tells the game server
// which tool made the upload.
const clientName = "metaplay-cli"

// Client makes requests to the admin API of one game server.
type Client struct {
	http *metahttp.Client
}

// NewClient returns a client for the admin API at baseURL, eg, 'https://<host>'.
func NewClient(tokenSet *auth.TokenSet, baseURL string) *Client {
	return &Client{http: NewHTTPClient(tokenSet, baseURL)}
}

// NewHTTPClient returns an HTTP client for the admin API at baseURL, eg, 'https://<host>'.
func NewHTTPClient(tokenSet *auth.TokenSet, baseURL string) *metahttp.Client {
	httpClient := metahttp.NewJSONClient(tokenSet, baseURL)
	// Don't follow redirects. The admin API only redirects when the credentials fail.
	httpClient.Resty.SetRedirectPolicy(resty.RedirectPolicyFunc(func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}))
	return httpClient
}

// responseError returns an error for a failed admin API response. The server reports errors
// as {"error":{"message":"...","details":"..."}}; other bodies are shown as they are.
func responseError(action string, resp *resty.Response) error {
	if body, ok := parseErrorBody(resp); ok {
		cliErr := clierrors.Newf("%s: %s", action, body.Message)
		if body.Details != "" {
			cliErr = cliErr.WithDetails(body.Details)
		}
		return cliErr
	}

	cliErr := clierrors.Newf("%s: the server responded with status %d", action, resp.StatusCode())
	if text := strings.TrimSpace(resp.String()); text != "" {
		const maxLength = 1000
		if len(text) > maxLength {
			text = strings.ToValidUTF8(text[:maxLength], "") + "..."
		}
		cliErr = cliErr.WithDetails(text)
	}
	switch resp.StatusCode() {
	case http.StatusUnauthorized, http.StatusForbidden:
		cliErr = cliErr.WithSuggestion("Check that you have the permissions for this operation in the environment")
	}
	return cliErr
}

type errorBody struct {
	Message string `json:"message"`
	Details string `json:"details"`
}

// parseErrorBody returns the server's error from a response, if the response has one.
func parseErrorBody(resp *resty.Response) (errorBody, bool) {
	var body struct {
		Error errorBody `json:"error"`
	}
	if err := json.Unmarshal(resp.Body(), &body); err != nil || body.Error.Message == "" {
		return errorBody{}, false
	}
	return body.Error, true
}
