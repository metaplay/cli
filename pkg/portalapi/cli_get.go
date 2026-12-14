/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"fmt"
	"net/http"
	"regexp"

	"sigs.k8s.io/json"

	"github.com/metaplay/cli/pkg/metahttp"
)

// Check UUIDs before normalization because the CLI API requires the hyphenated wire format.
var cliUUIDPattern = regexp.MustCompile(`^([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}|00000000-0000-0000-0000-000000000000|ffffffff-ffff-ffff-ffff-ffffffffffff)$`)

// IsValidUUID reports whether value matches the portal CLI API UUID format.
func IsValidUUID(value string) bool { return cliUUIDPattern.MatchString(value) }

func cliGet[T any](c *Client, path string) (*T, error) {
	// Use the configured client, but handle the CLI error envelope here. The
	// general JSON helper logs unrecognized error bodies, including proxy HTML.
	resp, err := c.httpClient.Resty.R().Get(path)
	if err != nil {
		return nil, fmt.Errorf("request to Portal failed: %w", err)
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
	return cliMethodResponseError(http.MethodGet, status, endpoint, body)
}

func cliMethodResponseError(method string, status int, endpoint string, body []byte) error {
	fallback := &metahttp.HTTPError{Method: method, URL: endpoint, StatusCode: status, Body: body}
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
	case "INVALID_REQUEST", "UNAUTHORIZED", "AGREEMENT_REQUIRED", "AGREEMENT_NOT_FOUND", "FORBIDDEN", "PROJECT_NOT_FOUND", "ENVIRONMENT_NOT_FOUND", "ACCOUNT_CONFLICT", "INTERNAL_ERROR", "SERVICE_UNAVAILABLE",
		"CREATION_OPTION_UNAVAILABLE", "ENVIRONMENT_NAME_TAKEN", "PROJECT_ADMIN_REQUIRED", "PROVISIONING_UNAVAILABLE",
		"FREE_ORGANIZATION_ROLE_REQUIRED", "FREE_VERIFICATION_REQUIRED", "FREE_SHARED_CAPACITY", "FREE_USER_QUOTA",
		"FREE_CAPACITY_AVAILABLE", "FREE_AVAILABILITY_CHANGED",
		"FREE_PROVISIONING_REFUSED", "FREE_PROVISIONING_UNCERTAIN", "FREE_TEMPORARILY_UNAVAILABLE",
		"SDK_ARCHIVE_UNAVAILABLE", "SDK_ARCHIVE_NOT_FOUND", "SDK_VERSION_NOT_FOUND":
		fallback.Message = apiErr.Code
		return &CLIAPIError{CliError: apiErr, HTTPError: fallback}
	default:
		return fallback
	}
}
