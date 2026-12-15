/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/metaplay/cli/pkg/auth"
)

func TestDeleteEnvironment(t *testing.T) {
	sending := acceptedReceipt[:len(acceptedReceipt)-1] + `,"state":"sending","releasedAt":null}`
	released := strings.Replace(sending, "sending", "released", 1)
	for _, tc := range []struct {
		name   string
		status int
		body   string
		state  DeleteEnvironmentResponseState
	}{
		{"sending", 202, sending, "sending"},
		{"acknowledged", 202, strings.Replace(sending, "sending", "acknowledged", 1), "acknowledged"},
		{"released", 202, strings.Replace(released, "null", `"2026-01-02T03:04:05Z"`, 1), "released"},
		{"wrong status", 200, sending, ""},
		{"redirect", 307, "", ""},
		{"disconnect", 0, "", ""},
		{"truncated", 202, sending[:30], ""},
		{"different UUID", 202, strings.Replace(sending, statusEnvironmentUUID, "831bceaa-80af-434a-83e4-d0e094fdfec5", 1), ""},
		{"compact UUID", 202, strings.Replace(sending, statusEnvironmentUUID, strings.Repeat("0", 32), 1), ""},
		{"duplicate", 202, strings.Replace(sending, "{", `{"state":"released",`, 1), ""},
		{"wrong acceptance", 202, strings.Replace(sending, "accepted", "pending", 1), ""},
		{"blank ID", 202, strings.Replace(sending, "blue-game-dev", " ", 1), ""},
		{"blank name", 202, strings.Replace(sending, "Dev", " ", 1), ""},
		{"missing URL", 202, strings.Replace(sending, "portalUrl", "url", 1), ""},
		{"unknown state", 202, strings.Replace(sending, "sending", "removed", 1), ""},
		{"missing release field", 202, strings.Replace(sending, "releasedAt", "ReleasedAt", 1), ""},
		{"premature release", 202, strings.Replace(sending, "null", `"2026-01-02T03:04:05Z"`, 1), ""},
		{"missing release time", 202, released, ""},
		{"blank release time", 202, strings.Replace(released, "null", `" "`, 1), ""},
		{"unknown code", 409, `{"code":"UNKNOWN","message":"private"}`, ""},
		{"wrong code for status", 503, `{"code":"FORBIDDEN","message":"private"}`, ""},
		{"duplicate code", 409, `{"code":"UNKNOWN","code":"ACCOUNT_CONFLICT","message":"private"}`, ""},
		{"missing message", 403, `{"code":"FORBIDDEN"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 1 {
					w.WriteHeader(500)
					return
				}
				body, err := io.ReadAll(r.Body)
				if err != nil || len(body) != 0 || r.Method != http.MethodDelete || r.RequestURI != "/api/cli/v1/environments/"+statusEnvironmentUUID || r.Header.Get("Authorization") != "Bearer test-token" {
					t.Error("unexpected deletion request")
				}
				if tc.status == 0 {
					panic(http.ErrAbortHandler)
				}
				w.Header().Set("Location", "/elsewhere")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			got, err := client.DeleteEnvironment(t.Context(), statusEnvironmentUUID)
			if calls.Load() != 1 {
				t.Fatalf("got %d requests", calls.Load())
			}
			if tc.state == "" {
				if got != nil || !errors.Is(err, ErrEnvironmentDeletionUncertain) || strings.Contains(err.Error(), "private") {
					t.Fatalf("expected uncertain deletion, got %v, %v", got, err)
				}
			} else if err != nil || got == nil || got.State != tc.state || got.EnvironmentUuid.String() != statusEnvironmentUUID || (got.ReleasedAt != nil) != (tc.state == "released") {
				t.Fatalf("unexpected receipt %v, %v", got, err)
			}
		})
	}
}

func TestDeleteEnvironmentErrors(t *testing.T) {
	for _, tc := range []struct {
		status    int
		code      string
		uncertain bool
	}{
		{400, "INVALID_REQUEST", false},
		{401, "UNAUTHORIZED", false},
		{403, "FORBIDDEN", false},
		{404, "ENVIRONMENT_NOT_FOUND", false},
		{409, "ACCOUNT_CONFLICT", false},
		{409, "ENVIRONMENT_PROVISIONING", false},
		{409, "ENVIRONMENT_REMOVAL_REQUIRES_SUPPORT", false},
		{503, "ENVIRONMENT_READINESS_UNKNOWN", false},
		{503, "ENVIRONMENT_REMOVAL_RETRYABLE", false},
		{503, "SERVICE_UNAVAILABLE", true},
		{500, "INTERNAL_ERROR", true},
	} {
		t.Run(tc.code, func(t *testing.T) {
			var calls atomic.Int32
			client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"code":"`+tc.code+`","message":"private"}`)
			})
			got, err := client.DeleteEnvironment(t.Context(), statusEnvironmentUUID)
			apiErr, ok := errors.AsType[*CLIAPIError](err)
			if got != nil || !ok || apiErr.Code != tc.code || apiErr.HTTPError.StatusCode != tc.status || apiErr.HTTPError.Method != http.MethodDelete ||
				strings.Contains(err.Error(), "private") || errors.Is(err, ErrEnvironmentDeletionUncertain) != tc.uncertain || calls.Load() != 1 {
				t.Fatalf("unexpected response %v, %v after %d requests", got, err, calls.Load())
			}
		})
	}
}

func TestDeleteEnvironmentInvalidUUID(t *testing.T) {
	client := environmentClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	if _, err := client.DeleteEnvironment(t.Context(), "../dev"); err == nil || errors.Is(err, ErrEnvironmentDeletionUncertain) {
		t.Fatal("expected local validation failure")
	}
}

func TestDeleteEnvironmentUsesFreshHTTP1Connection(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			if r.ProtoMajor != 1 || !r.Close {
				t.Error("expected a single-use HTTP/1 connection")
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"code":"FORBIDDEN","message":""}`)
		} else if r.ProtoMajor != 2 {
			t.Error("shared transport should still negotiate HTTP/2")
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	client := NewClient(&auth.TokenSet{AccessToken: "test-token"})
	client.httpClient.BaseURL = server.URL
	client.httpClient.Resty.SetTransport(server.Client().Transport)
	_, err := client.DeleteEnvironment(t.Context(), statusEnvironmentUUID)
	if apiErr, ok := errors.AsType[*CLIAPIError](err); !ok || apiErr.Code != "FORBIDDEN" {
		t.Fatalf("expected refusal, got %v", err)
	}
	resp, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}
