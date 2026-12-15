/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	kjson "sigs.k8s.io/json"
)

const freeEnvironmentWaitlistPath = "/api/cli/v1/free-environment-waitlist"

// GetFreeEnvironmentWaitlist returns the caller's current signup, if any.
func (c *Client) GetFreeEnvironmentWaitlist(ctx context.Context) (*GetFreeEnvironmentWaitlistResponse, error) {
	signedUpAt, err := c.freeEnvironmentWaitlist(ctx, http.MethodGet, nil)
	if err != nil {
		return nil, err
	}
	return &GetFreeEnvironmentWaitlistResponse{SignedUpAt: signedUpAt}, nil
}

// JoinFreeEnvironmentWaitlist signs up the caller using the selected project's eligibility.
func (c *Client) JoinFreeEnvironmentWaitlist(ctx context.Context, projectUUID string) (*JoinFreeEnvironmentWaitlistResponse, error) {
	var request JoinFreeEnvironmentWaitlistJSONRequestBody
	if !IsValidUUID(projectUUID) || request.ProjectUuid.UnmarshalText([]byte(projectUUID)) != nil {
		return nil, errors.New("invalid project UUID")
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	signedUpAt, err := c.freeEnvironmentWaitlist(ctx, http.MethodPut, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	if signedUpAt == nil {
		return nil, errors.New("missing waitlist signup confirmation from portal")
	}
	return &JoinFreeEnvironmentWaitlistResponse{SignedUpAt: *signedUpAt}, nil
}

// LeaveFreeEnvironmentWaitlist removes the caller's signup.
func (c *Client) LeaveFreeEnvironmentWaitlist(ctx context.Context) (*LeaveFreeEnvironmentWaitlistResponse, error) {
	signedUpAt, err := c.freeEnvironmentWaitlist(ctx, http.MethodDelete, nil)
	if err != nil {
		return nil, err
	}
	if signedUpAt != nil {
		return nil, errors.New("waitlist signup still present in portal")
	}
	return &LeaveFreeEnvironmentWaitlistResponse{}, nil
}

func (c *Client) freeEnvironmentWaitlist(ctx context.Context, method string, payload io.Reader) (*string, error) {
	endpoint := c.httpClient.BaseURL + freeEnvironmentWaitlistPath
	req, err := http.NewRequestWithContext(ctx, method, endpoint, payload)
	if err != nil {
		return nil, errors.New("invalid portal endpoint")
	}
	req.GetBody = nil
	status, body, err := c.environmentRequestOnce(req)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, cliMethodResponseError(method, status, endpoint, body)
	}
	// A missing field must never look like an explicit null confirming removal.
	var wire struct {
		SignedUpAt json.RawMessage `json:"signedUpAt"`
	}
	var signedUpAt *string
	duplicates, err := kjson.UnmarshalStrict(body, &wire, kjson.DisallowDuplicateFields)
	if err != nil || len(duplicates) != 0 || !utf8.Valid(body) || json.Unmarshal(wire.SignedUpAt, &signedUpAt) != nil ||
		(signedUpAt != nil && strings.TrimSpace(*signedUpAt) == "") {
		return nil, errors.New("invalid waitlist response from portal")
	}
	return signedUpAt, nil
}
