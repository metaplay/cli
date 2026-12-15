/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	kjson "sigs.k8s.io/json"

	"github.com/metaplay/cli/pkg/metahttp"
)

// ErrEnvironmentDeletionUncertain means Portal may have accepted the deletion.
var ErrEnvironmentDeletionUncertain = errors.New("could not confirm environment deletion")

// DeleteEnvironment requests removal once, using the live environment UUID.
func (c *Client) DeleteEnvironment(ctx context.Context, environmentUUID string) (*DeleteEnvironmentResponse, error) {
	if !IsValidUUID(environmentUUID) {
		return nil, errors.New("invalid environment UUID")
	}
	endpoint := c.httpClient.BaseURL + "/api/cli/v1/environments/" + environmentUUID
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return nil, errors.New("invalid portal endpoint")
	}

	status, body, err := c.environmentRequestOnce(req)
	if err != nil || !utf8.Valid(body) {
		return nil, ErrEnvironmentDeletionUncertain
	}
	if status != http.StatusAccepted {
		return nil, deletionResponseError(status, endpoint, body)
	}

	var receipt DeleteEnvironmentResponse
	var wire struct {
		UUID       string          `json:"environmentUuid"`
		ReleasedAt json.RawMessage `json:"releasedAt"`
	}
	duplicates, err := kjson.UnmarshalStrict(body, &receipt, kjson.DisallowDuplicateFields)
	if err != nil || len(duplicates) != 0 || kjson.UnmarshalCaseSensitivePreserveInts(body, &wire) != nil ||
		!strings.EqualFold(wire.UUID, environmentUUID) || len(wire.ReleasedAt) == 0 ||
		receipt.Status != DeleteEnvironmentResponseStatusAccepted || strings.TrimSpace(receipt.EnvironmentId) == "" ||
		strings.TrimSpace(receipt.Name) == "" || strings.TrimSpace(receipt.PortalUrl) == "" {
		return nil, ErrEnvironmentDeletionUncertain
	}
	switch receipt.State {
	case DeleteEnvironmentResponseStateSending, DeleteEnvironmentResponseStateAcknowledged:
		if receipt.ReleasedAt != nil {
			return nil, ErrEnvironmentDeletionUncertain
		}
	case DeleteEnvironmentResponseStateReleased:
		if receipt.ReleasedAt == nil || strings.TrimSpace(*receipt.ReleasedAt) == "" {
			return nil, ErrEnvironmentDeletionUncertain
		}
	default:
		return nil, ErrEnvironmentDeletionUncertain
	}
	return &receipt, nil
}

var deletionStatuses = map[string]int{
	"INVALID_REQUEST":                      http.StatusBadRequest,
	"UNAUTHORIZED":                         http.StatusUnauthorized,
	"FORBIDDEN":                            http.StatusForbidden,
	"ENVIRONMENT_NOT_FOUND":                http.StatusNotFound,
	"ACCOUNT_CONFLICT":                     http.StatusConflict,
	"ENVIRONMENT_PROVISIONING":             http.StatusConflict,
	"ENVIRONMENT_REMOVAL_REQUIRES_SUPPORT": http.StatusConflict,
	"ENVIRONMENT_READINESS_UNKNOWN":        http.StatusServiceUnavailable,
	"ENVIRONMENT_REMOVAL_RETRYABLE":        http.StatusServiceUnavailable,
	"SERVICE_UNAVAILABLE":                  http.StatusServiceUnavailable,
	"INTERNAL_ERROR":                       http.StatusInternalServerError,
}

func deletionResponseError(status int, endpoint string, body []byte) error {
	var payload struct {
		CliError
		Message *string `json:"message"`
	}
	duplicates, err := kjson.UnmarshalStrict(body, &payload, kjson.DisallowDuplicateFields)
	if err != nil || len(duplicates) != 0 || payload.Message == nil || deletionStatuses[payload.Code] != status {
		return ErrEnvironmentDeletionUncertain
	}
	payload.CliError.Message = *payload.Message
	apiErr := &CLIAPIError{CliError: payload.CliError, HTTPError: &metahttp.HTTPError{
		Method: http.MethodDelete, URL: endpoint, StatusCode: status, Message: payload.Code,
	}}
	if payload.Code == "INTERNAL_ERROR" || payload.Code == "SERVICE_UNAVAILABLE" {
		apiErr.HTTPError.MayHaveBeenProcessed = true
		return fmt.Errorf("%w: %w", ErrEnvironmentDeletionUncertain, apiErr)
	}
	return apiErr
}
