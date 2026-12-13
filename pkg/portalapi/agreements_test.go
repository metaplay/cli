/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/metaplay/cli/pkg/metahttp"
)

const zeroAgreementID = "00000000-0000-0000-0000-000000000000"

func TestListAgreementsInvalidResponse(t *testing.T) {
	const valid = `{"agreements":[{"agreementId":"` + zeroAgreementID + `","name":"Terms","version":"1","url":"https://example.com"}]}`
	for _, body := range []string{
		`{}`,
		`{"agreements":null}`,
		`{"Agreements":[]}`,
		strings.Replace(valid, "agreementId", "agreementID", 1),
		strings.Replace(valid, "name", "Name", 1),
		strings.Replace(valid, "version", "Version", 1),
		strings.Replace(valid, "url", "URL", 1),
		strings.Replace(valid, zeroAgreementID, "invalid", 1),
		strings.Replace(valid, "https://example.com", "relative", 1),
		strings.Replace(valid, "https://example.com", "ftp://example.com", 1),
		strings.Replace(valid, "https://example.com", "https:///terms", 1),
		strings.Replace(valid, "https://example.com", "http://:80/terms", 1),
		strings.Replace(valid, "Terms", "", 1),
	} {
		client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, body) })
		if _, err := client.ListAgreements(t.Context()); err == nil {
			t.Errorf("accepted invalid response %s", body)
		}
	}
}

func TestAcceptAgreementRetry(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if r.Method != "PUT" || r.RequestURI != "/api/cli/v1/agreements/"+zeroAgreementID || r.Header.Get("Authorization") != "Bearer test-token" || err != nil || len(body) != 0 {
					t.Errorf("unexpected request %s %s body %q", r.Method, r.RequestURI, body)
				}
				if calls.Add(1) == 1 {
					w.WriteHeader(status)
					return
				}
				_, _ = fmt.Fprintf(w, `{"agreementId":"%s"}`, zeroAgreementID)
			})
			var id AcceptAgreementAgreementId
			for range 2 {
				result, err := client.AcceptAgreement(t.Context(), id)
				if err != nil || result.AgreementId != id {
					t.Fatalf("got %v, %v", result, err)
				}
			}
			if calls.Load() != 3 {
				t.Fatalf("expected 3 requests, got %d", calls.Load())
			}
		})
	}
}

func TestAcceptAgreementErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		known  bool
	}{
		{404, `{"code":"AGREEMENT_NOT_FOUND","message":"secret"}`, true},
		{404, `{"code":"UNKNOWN","message":"secret"}`, false},
		{404, `<html>secret</html>`, false},
		{200, `{"agreementID":"` + zeroAgreementID + `"}`, false},
		{200, `{"agreementId":null}`, false},
		{200, `{"agreementId":"11111111-1111-4111-8111-111111111111"}`, false},
	} {
		client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); _, _ = fmt.Fprint(w, tc.body) })
		_, err := client.AcceptAgreement(t.Context(), AcceptAgreementAgreementId{})
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("unexpected error %v for %s", err, tc.body)
		}
		if tc.status != 200 {
			var apiErr *CLIAPIError
			var httpErr *metahttp.HTTPError
			if !errors.As(err, &httpErr) || httpErr.Method != "PUT" || httpErr.StatusCode != tc.status || errors.As(err, &apiErr) != tc.known || tc.known && apiErr.Code != "AGREEMENT_NOT_FOUND" {
				t.Fatalf("unexpected error %v for %s", err, tc.body)
			}
		}
	}
}
