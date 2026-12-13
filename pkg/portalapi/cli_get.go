/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"fmt"
	"net/http"

	"sigs.k8s.io/json"

	"github.com/metaplay/cli/pkg/metahttp"
)

func cliGet[T any](c *Client, path string) (*T, error) {
	// Use the configured client, but handle the CLI error envelope here. The
	// general JSON helper logs unrecognized error bodies, including proxy HTML.
	resp, err := c.httpClient.Resty.R().Get(path)
	if err != nil {
		return nil, fmt.Errorf("Portal GET: %w", err)
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, cliResponseError(resp.StatusCode(), c.httpClient.BaseURL+path, resp.Body())
	}
	var result *T
	if err := json.UnmarshalCaseSensitivePreserveInts(resp.Body(), &result); err != nil || result == nil {
		return nil, fmt.Errorf("invalid Portal response for %s", path)
	}
	return result, nil
}

// CLIAPIError identifies a recognized Portal error by its stable code.
type CLIAPIError struct {
	CliError
	HTTPError *metahttp.HTTPError
}

// Error reports the HTTP status and stable code without printing the response body.
func (e *CLIAPIError) Error() string { return e.HTTPError.Error() }

// Unwrap exposes the underlying HTTP error for status checks.
func (e *CLIAPIError) Unwrap() error { return e.HTTPError }

func cliResponseError(status int, endpoint string, body []byte) error {
	fallback := &metahttp.HTTPError{Method: http.MethodGet, URL: endpoint, StatusCode: status, Body: body}
	// An empty message is valid. Use a pointer to distinguish missing or null.
	var payload struct {
		CliError
		Message *string `json:"message"`
	}
	if err := json.UnmarshalCaseSensitivePreserveInts(body, &payload); err != nil || payload.Message == nil {
		return fallback
	}
	apiErr := payload.CliError
	apiErr.Message = *payload.Message
	switch apiErr.Code {
	case "INVALID_REQUEST", "UNAUTHORIZED", "AGREEMENT_REQUIRED", "FORBIDDEN", "PROJECT_NOT_FOUND", "ACCOUNT_CONFLICT", "INTERNAL_ERROR", "SERVICE_UNAVAILABLE":
		fallback.Message = apiErr.Code
		return &CLIAPIError{CliError: apiErr, HTTPError: fallback}
	default:
		return fallback
	}
}
