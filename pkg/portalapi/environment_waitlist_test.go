/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

const waitlistTimestamp = "2026-02-01T12:30:00Z"
const joinedWaitlist = `{"signedUpAt":"` + waitlistTimestamp + `"}`
const absentWaitlist = `{"signedUpAt":null}`

func TestFreeEnvironmentWaitlist(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		for _, tc := range []struct {
			name    string
			status  int
			body    string
			success bool
		}{
			{"joined", 200, joinedWaitlist, method != http.MethodDelete},
			{"absent", 200, absentWaitlist, method != http.MethodPut},
			{"missing field", 200, "{}", false},
			{"wrong case", 200, `{"SignedUpAt":null}`, false},
			{"duplicate", 200, `{"signedUpAt":"private","signedUpAt":null}`, false},
			{"empty", 200, `{"signedUpAt":" "}`, false},
			{"wrong type", 200, `{"signedUpAt":false}`, false},
			{"malformed", 200, "private", false},
			{"redirect", 307, "private", false},
			{"denied", 403, `{"code":"FORBIDDEN","message":"private"}`, false},
			{"rate limit", 429, "private", false},
			{"server failure", 503, "private", false},
			{"connection lost", 0, "", false},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				var calls atomic.Int32
				client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
					if calls.Add(1) > 1 {
						w.WriteHeader(500)
						return
					}
					if r.Method != method || r.RequestURI != "/api/cli/v1/free-environment-waitlist" || r.Header.Get("Authorization") != "Bearer test-token" {
						t.Error("unexpected waitlist request")
					}
					want := ""
					if method == http.MethodPut {
						want = `{"projectUuid":"` + statusProjectUUID + `"}`
						if r.Header.Get("Content-Type") != "application/json" {
							t.Error("expected JSON request")
						}
					}
					if body, err := io.ReadAll(r.Body); err != nil || string(body) != want {
						t.Error("unexpected waitlist body")
					}
					if tc.status == 0 {
						panic(http.ErrAbortHandler)
					}
					w.Header().Set("Location", "/elsewhere")
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				})
				var err error
				switch method {
				case http.MethodGet:
					var got *GetFreeEnvironmentWaitlistResponse
					got, err = client.GetFreeEnvironmentWaitlist(t.Context())
					if tc.success && (got == nil || (got.SignedUpAt == nil) != (tc.body == absentWaitlist) || (got.SignedUpAt != nil && *got.SignedUpAt != waitlistTimestamp)) {
						t.Errorf("unexpected status %+v", got)
					}
				case http.MethodPut:
					var got *JoinFreeEnvironmentWaitlistResponse
					got, err = client.JoinFreeEnvironmentWaitlist(t.Context(), statusProjectUUID)
					if tc.success && (got == nil || got.SignedUpAt != waitlistTimestamp) {
						t.Errorf("unexpected signup %+v", got)
					}
				case http.MethodDelete:
					var got *LeaveFreeEnvironmentWaitlistResponse
					got, err = client.LeaveFreeEnvironmentWaitlist(t.Context())
					if tc.success && (got == nil || got.SignedUpAt != nil) {
						t.Errorf("unexpected removal %+v", got)
					}
				}
				if calls.Load() != 1 || (err == nil) != tc.success || (err != nil && strings.Contains(err.Error(), "private")) {
					t.Fatalf("got %d requests, error %v", calls.Load(), err)
				}
				if tc.status == 403 {
					apiErr, ok := errors.AsType[*CLIAPIError](err)
					if !ok || apiErr.Code != "FORBIDDEN" || apiErr.HTTPError.Method != method {
						t.Fatal(err)
					}
				}
			})
		}
	}
}

func TestJoinFreeEnvironmentWaitlist_InvalidUUID(t *testing.T) {
	client := environmentClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	if _, err := client.JoinFreeEnvironmentWaitlist(t.Context(), strings.ReplaceAll(statusProjectUUID, "-", "")); err == nil {
		t.Error("accepted invalid project UUID")
	}
}
