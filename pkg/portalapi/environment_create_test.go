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

const acceptedReceipt = `{"environmentUuid":"` + statusEnvironmentUUID + `","environmentId":"blue-game-dev","name":"Dev","status":"accepted","portalUrl":"https://example.com/dev"}`

func TestCreateProjectEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		refusal string
	}{
		{"accepted", 202, acceptedReceipt, ""},
		{"name taken", 409, `{"code":"ENVIRONMENT_NAME_TAKEN","message":"private","details":{"field":"name"}}`, "ENVIRONMENT_NAME_TAKEN"},
		{"unavailable", 503, `{"code":"PROVISIONING_UNAVAILABLE","message":"private"}`, "PROVISIONING_UNAVAILABLE"},
		{"provisioning refusal", 502, `{"code":"FREE_PROVISIONING_REFUSED","message":"private"}`, "FREE_PROVISIONING_REFUSED"},
		{"provisioning uncertain", 502, `{"code":"FREE_PROVISIONING_UNCERTAIN","message":"private"}`, ""},
		{"unexpected status", 200, acceptedReceipt, ""},
		{"redirect", 307, "", ""},
		{"rate limit", 429, "private", ""},
		{"conflicting refusals", 502, `{"code":"FREE_PROVISIONING_UNCERTAIN","code":"FREE_PROVISIONING_REFUSED","message":"private"}`, ""},
		{"unknown code", 409, `{"code":"UNKNOWN","message":"private"}`, ""},
		{"wrong status for code", 500, `{"code":"ENVIRONMENT_NAME_TAKEN","message":"private"}`, ""},
		{"service failure", 503, `{"code":"SERVICE_UNAVAILABLE","message":"private"}`, ""},
		{"connection lost", 0, "", ""},
		{"truncated", 202, acceptedReceipt[:30], ""},
		{"missing UUID", 202, strings.Replace(acceptedReceipt, "environmentUuid", "EnvironmentUuid", 1), ""},
		{"invalid UUID", 202, strings.Replace(acceptedReceipt, statusEnvironmentUUID, strings.Repeat("0", 32), 1), ""},
		{"duplicate name", 202, strings.Replace(acceptedReceipt, "{", `{"name":"Other",`, 1), ""},
		{"wrong name", 202, strings.Replace(acceptedReceipt, "Dev", "Other", 1), ""},
		{"no ID", 202, strings.Replace(acceptedReceipt, "blue-game-dev", "", 1), ""},
		{"no URL", 202, strings.Replace(acceptedReceipt, "portalUrl", "url", 1), ""},
		{"wrong status", 202, strings.Replace(acceptedReceipt, "accepted", "pending", 1), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 1 {
					w.WriteHeader(500)
					return
				}
				body, err := io.ReadAll(r.Body)
				if err != nil || r.Method != http.MethodPost || r.RequestURI != "/api/cli/v1/projects/"+statusProjectUUID+"/environments" ||
					r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("Content-Type") != "application/json" ||
					string(body) != `{"name":"Dev","optionId":"opaque/id"}` {
					t.Error("unexpected creation request")
				}
				if tc.status == 0 {
					panic(http.ErrAbortHandler)
				}
				w.Header().Set("Location", "/elsewhere")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			got, err := client.CreateProjectEnvironment(t.Context(), statusProjectUUID, CreateProjectEnvironmentJSONRequestBody{Name: "Dev", OptionId: "opaque/id"})
			if calls.Load() != 1 {
				t.Fatalf("got %d requests", calls.Load())
			}
			if tc.name == "accepted" {
				if err != nil || got == nil || got.EnvironmentId != "blue-game-dev" {
					t.Fatalf("receipt %+v, error %v", got, err)
				}
				return
			}
			if got != nil || err == nil || strings.Contains(err.Error(), "private") || errors.Is(err, ErrEnvironmentCreationUncertain) != (tc.refusal == "") {
				t.Fatalf("receipt %+v, error %v", got, err)
			}
			if tc.refusal != "" {
				apiErr, ok := errors.AsType[*CLIAPIError](err)
				if !ok || apiErr.Code != tc.refusal || apiErr.HTTPError.Method != http.MethodPost {
					t.Fatal(err)
				}
				if tc.status == 409 && (apiErr.Details == nil || apiErr.Details.Field != "name") {
					t.Fatal("missing field detail")
				}
			}
		})
	}
}

func TestReconcileProjectEnvironmentStatus(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"success", 200, projectStatusJSON},
		{"redirect", 302, ""},
		{"service failure", 503, ""},
		{"wrong project", 200, strings.ReplaceAll(projectStatusJSON, statusProjectUUID, statusEnvironmentUUID)},
		{"invalid response", 200, "{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.RequestURI != "/api/cli/v1/projects/"+statusProjectUUID+"/environment-status" || r.Header.Get("Authorization") != "Bearer test-token" {
					t.Error("unexpected status request")
				}
				w.Header().Set("Location", "/elsewhere")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			got, err := client.ReconcileProjectEnvironmentStatus(t.Context(), statusProjectUUID)
			if calls.Load() != 1 || (err == nil) != (tc.name == "success") || (got != nil) != (err == nil) {
				t.Fatalf("got %d requests, status %+v, error %v", calls.Load(), got, err)
			}
		})
	}
}

func TestEnvironmentCreation_InvalidInput(t *testing.T) {
	client := environmentClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	for _, tc := range []struct{ uuid, name, option string }{
		{"blue-game", "Dev", "small"},
		{statusProjectUUID, "D", "small"},
		{statusProjectUUID, strings.Repeat("x", 51), "small"},
		{statusProjectUUID, "Dev", ""},
	} {
		_, err := client.CreateProjectEnvironment(t.Context(), tc.uuid, CreateProjectEnvironmentJSONRequestBody{Name: tc.name, OptionId: tc.option})
		if err == nil || errors.Is(err, ErrEnvironmentCreationUncertain) {
			t.Errorf("expected local validation error, got %v", err)
		}
	}
	if _, err := client.ReconcileProjectEnvironmentStatus(t.Context(), "blue-game"); err == nil {
		t.Error("accepted invalid project UUID")
	}
}
