/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	kjson "sigs.k8s.io/json"
)

// ErrEnvironmentCreationUncertain means creation may have succeeded. Check
// project status before considering another request.
var ErrEnvironmentCreationUncertain = errors.New("could not confirm environment creation")

// CreateProjectEnvironment submits one request and returns the acceptance receipt.
func (c *Client) CreateProjectEnvironment(ctx context.Context, projectUUID string, request CreateProjectEnvironmentJSONRequestBody) (*CreateProjectEnvironmentResponse, error) {
	if !IsValidUUID(projectUUID) {
		return nil, errors.New("invalid project UUID")
	}
	if n := utf8.RuneCountInString(request.Name); n < 2 || n > 50 || request.OptionId == "" ||
		!utf8.ValidString(request.Name) || !utf8.ValidString(request.OptionId) {
		return nil, errors.New("invalid environment name or creation option")
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	endpoint := c.httpClient.BaseURL + "/api/cli/v1/projects/" + projectUUID + "/environments"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, errors.New("invalid portal endpoint")
	}
	req.GetBody = nil // Never replay the creation payload.
	status, body, err := c.environmentRequestOnce(req)
	if err != nil {
		return nil, ErrEnvironmentCreationUncertain
	}
	if status != http.StatusAccepted {
		return nil, creationResponseError(status, endpoint, body)
	}
	var receipt CreateProjectEnvironmentResponse
	var wire struct {
		UUID string `json:"environmentUuid"`
	}
	duplicates, err := kjson.UnmarshalStrict(body, &receipt, kjson.DisallowDuplicateFields)
	if err != nil || len(duplicates) != 0 || !utf8.Valid(body) ||
		kjson.UnmarshalCaseSensitivePreserveInts(body, &wire) != nil || !IsValidUUID(wire.UUID) ||
		receipt.Status != CreateProjectEnvironmentResponseStatusAccepted ||
		strings.TrimSpace(receipt.EnvironmentId) == "" || strings.TrimSpace(receipt.PortalUrl) == "" ||
		receipt.Name != request.Name {
		return nil, ErrEnvironmentCreationUncertain
	}
	return &receipt, nil
}

// A refusal establishes that creation did not start only when both the
// status and code match the creation endpoint's contract.
var creationRefusals = map[string]int{
	"INVALID_REQUEST":                 http.StatusBadRequest,
	"UNAUTHORIZED":                    http.StatusUnauthorized,
	"FORBIDDEN":                       http.StatusForbidden,
	"AGREEMENT_REQUIRED":              http.StatusForbidden,
	"PROJECT_ADMIN_REQUIRED":          http.StatusForbidden,
	"FREE_ORGANIZATION_ROLE_REQUIRED": http.StatusForbidden,
	"FREE_VERIFICATION_REQUIRED":      http.StatusForbidden,
	"PROJECT_NOT_FOUND":               http.StatusNotFound,
	"ACCOUNT_CONFLICT":                http.StatusConflict,
	"CREATION_OPTION_UNAVAILABLE":     http.StatusConflict,
	"ENVIRONMENT_NAME_TAKEN":          http.StatusConflict,
	"FREE_SHARED_CAPACITY":            http.StatusConflict,
	"FREE_USER_QUOTA":                 http.StatusConflict,
	"FREE_PROVISIONING_REFUSED":       http.StatusBadGateway,
	"PROVISIONING_UNAVAILABLE":        http.StatusServiceUnavailable,
	"FREE_TEMPORARILY_UNAVAILABLE":    http.StatusServiceUnavailable,
}

func creationResponseError(status int, endpoint string, body []byte) error {
	var refusal CliError
	if duplicates, err := kjson.UnmarshalStrict(body, &refusal, kjson.DisallowDuplicateFields); err != nil || len(duplicates) != 0 || !utf8.Valid(body) {
		return ErrEnvironmentCreationUncertain
	}
	err := cliMethodResponseError(http.MethodPost, status, endpoint, body)
	apiErr, ok := errors.AsType[*CLIAPIError](err)
	if !ok {
		return ErrEnvironmentCreationUncertain
	}
	if creationRefusals[apiErr.Code] == status {
		if apiErr.Details != nil && apiErr.Details.Quota != nil {
			// A malformed optional quota cannot invalidate a definitive refusal
			// or supply identifiers that were missing from the response.
			var wire struct {
				Details struct {
					Quota json.RawMessage `json:"quota"`
				} `json:"details"`
			}
			if kjson.UnmarshalCaseSensitivePreserveInts(body, &wire) != nil || validateFreeQuota(wire.Details.Quota) != nil {
				apiErr.Details.Quota = nil
			}
		}
		return apiErr
	}
	apiErr.HTTPError.MayHaveBeenProcessed = true
	return fmt.Errorf("%w: %w", ErrEnvironmentCreationUncertain, apiErr)
}

// ReconcileProjectEnvironmentStatus reads project status once after an uncertain creation.
func (c *Client) ReconcileProjectEnvironmentStatus(ctx context.Context, projectUUID string) (*GetProjectEnvironmentStatusResponse, error) {
	if !IsValidUUID(projectUUID) {
		return nil, errors.New("invalid project UUID")
	}
	endpoint := c.httpClient.BaseURL + "/api/cli/v1/projects/" + projectUUID + "/environment-status"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("invalid portal endpoint")
	}
	status, body, err := c.environmentRequestOnce(req)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, cliResponseError(status, endpoint, body)
	}
	var result projectStatus
	if result.UnmarshalJSON(body) != nil {
		return nil, errors.New("invalid project status from portal")
	}
	return result.forProject(projectUUID)
}

// Use the configured transport and headers without Resty's retries or logging.
// Redirect policy is local to this request.
func (c *Client) environmentRequestOnce(req *http.Request) (int, []byte, error) {
	config := c.httpClient.Resty
	req.Header = config.Header.Clone()
	req.Header.Set("Authorization", "Bearer "+config.Token)
	if req.Method == http.MethodPost || req.Method == http.MethodPut {
		req.Header.Set("Content-Type", "application/json")
	}
	client := *config.GetClient()
	if client.Transport == nil {
		client.Transport = http.DefaultTransport
	}
	// A reused connection can cause net/http to retry a GET on disconnect.
	if transport, ok := client.Transport.(*http.Transport); ok {
		single := transport.Clone()
		// HTTP/2 can replay a bodyless request after REFUSED_STREAM even
		// on a fresh connection. Restrict DELETE to a single HTTP/1 request.
		if req.Method == http.MethodDelete {
			single.Protocols = new(http.Protocols)
			single.Protocols.SetHTTP1(true)
			if single.TLSClientConfig != nil {
				single.TLSClientConfig.NextProtos = []string{"http/1.1"}
			}
			single.DisableKeepAlives = true
		}
		client.Transport = single
		defer client.CloseIdleConnections()
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, errors.New("request to portal failed")
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, errors.New("failed to read portal response")
	}
	return resp.StatusCode, body, nil
}
