/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"fmt"
	"net/http"
	"net/url"

	"sigs.k8s.io/json"

	"github.com/metaplay/cli/pkg/metahttp"
)

// ListProjectEnvironments returns the visible environments for a project human ID.
func (c *Client) ListProjectEnvironments(projectID ListProjectEnvironmentsProjectId) (*ListProjectEnvironmentsResponse, error) {
	if projectID == "" {
		return nil, fmt.Errorf("project ID is required")
	}
	path := "/api/cli/v1/projects/" + url.PathEscape(projectID) + "/environments"
	// Use the configured client, but handle the CLI error envelope here. The
	// general JSON helper logs unrecognized error bodies, including proxy HTML.
	resp, err := c.httpClient.Resty.R().Get(path)
	if err != nil {
		return nil, fmt.Errorf("list project environments: %w", err)
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, cliResponseError(resp.StatusCode(), c.httpClient.BaseURL+path, resp.Body())
	}
	var result ListProjectEnvironmentsResponse
	if err := json.UnmarshalCaseSensitivePreserveInts(resp.Body(), &result); err != nil {
		return nil, fmt.Errorf("decode project environments: %w", err)
	}
	// An empty array is valid. Missing and null both decode as nil.
	if result.Environments == nil {
		return nil, fmt.Errorf("missing environments in Portal response")
	}
	for i, env := range result.Environments {
		// All five strings have minLength 1.
		if env.EnvironmentId == "" || env.EnvironmentType == "" || env.HostingType == "" || env.Name == "" || env.StackDomain == "" {
			return nil, fmt.Errorf("missing or empty required field in environments[%d]", i)
		}
	}
	return &result, nil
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
