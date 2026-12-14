/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"sigs.k8s.io/json"
)

const agreementsPath = "/api/cli/v1/agreements"

// The schema allows the all-zero UUID. Check the wire value separately so a
// missing or null field cannot be mistaken for that ID.
type agreementIDField struct {
	ID string `json:"agreementId"`
}

// ListAgreements returns the outstanding agreements for the authenticated caller.
func (c *Client) ListAgreements(ctx context.Context) (*ListAgreementsResponse, error) {
	resp, err := c.httpClient.Resty.R().SetContext(ctx).Get(agreementsPath)
	if err != nil {
		return nil, fmt.Errorf("list agreements: %w", err)
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, cliResponseError(resp.StatusCode(), c.httpClient.BaseURL+agreementsPath, resp.Body())
	}
	var result ListAgreementsResponse
	var fields struct {
		Agreements []agreementIDField `json:"agreements"`
	}
	if json.UnmarshalCaseSensitivePreserveInts(resp.Body(), &fields) != nil || fields.Agreements == nil ||
		json.UnmarshalCaseSensitivePreserveInts(resp.Body(), &result) != nil {
		return nil, fmt.Errorf("invalid agreements response from Portal")
	}
	for i, a := range result.Agreements {
		u, err := url.Parse(a.Url)
		if !cliUUIDPattern.MatchString(fields.Agreements[i].ID) || a.Name == "" || a.Version == "" ||
			err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
			return nil, fmt.Errorf("invalid or missing required field in agreements[%d]", i)
		}
	}
	return &result, nil
}

// AcceptAgreement records consent to one specific agreement.
func (c *Client) AcceptAgreement(ctx context.Context, id AcceptAgreementAgreementId) (*AcceptAgreementResponse, error) {
	path := agreementsPath + "/" + id.String()
	// Repeating the same acceptance is safe even if the first response was lost.
	resp, err := c.httpClient.WithRepeatableRetries().Resty.R().SetContext(ctx).Put(path)
	if err != nil {
		return nil, fmt.Errorf("accept agreement: %w", err)
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, cliMethodResponseError(http.MethodPut, resp.StatusCode(), c.httpClient.BaseURL+path, resp.Body())
	}
	var result AcceptAgreementResponse
	var field agreementIDField
	if json.UnmarshalCaseSensitivePreserveInts(resp.Body(), &field) != nil || !cliUUIDPattern.MatchString(field.ID) ||
		json.UnmarshalCaseSensitivePreserveInts(resp.Body(), &result) != nil || result.AgreementId != id {
		return nil, fmt.Errorf("invalid or mismatched agreement ID in Portal response")
	}
	return &result, nil
}
