/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

const statusProjectUUID = "abcde012-3456-4789-8abc-0123456789ab"
const statusEnvironmentUUID = "00000000-0000-0000-0000-000000000000"

const restrictedStatus = `{
	"environmentUuid":"` + statusEnvironmentUUID + `","projectUuid":"` + statusProjectUUID + `",
	"environmentId":"blue-game-dev","name":"Dev","portalUrl":"https://example.com/dev",
	"stackDomain":"stack.example.com","hostingType":"hosted","environmentType":"development",
	"lifecycle":"active","infrastructure":{"status":"restricted"},"deployment":{"status":"unknown"},
	"actions":{"editEnvironment":{"available":false,"reason":"permission-required"},
	"manageMembers":{"available":false},"manageDeployment":{"available":false}}
}`

const projectStatusJSON = `{
	"projectUuid":"` + statusProjectUUID + `","projectId":"blue-game","portalUrl":"https://example.com",
	"createEnvironment":{"available":false},"creationOptions":[{"optionId":"dev","family":"development",
	"source":"subscription","size":"small","availableCount":null,"blockers":[]}],
	"environments":[` + restrictedStatus + `]
}`

func statusClient(t *testing.T, path, body string) *Client {
	t.Helper()
	return environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.RequestURI != path || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
		}
		_, _ = io.WriteString(w, body)
	})
}

func TestGetProjectEnvironmentStatus(t *testing.T) {
	id := strings.ToUpper(statusProjectUUID)
	client := statusClient(t, "/api/cli/v1/projects/"+id+"/environment-status", projectStatusJSON)
	result, err := client.GetProjectEnvironmentStatus(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Environments) != 1 || result.Environments[0].Infrastructure.Status != "restricted" ||
		result.Environments[0].Deployment.Status != "unknown" || result.Environments[0].Versions != nil ||
		len(result.CreationOptions) != 1 || result.CreationOptions[0].AvailableCount != nil {
		t.Fatalf("unexpected status %+v", result)
	}
}

func TestGetEnvironment(t *testing.T) {
	body := strings.Replace(restrictedStatus, `"restricted"`, `"future"`, 1)
	body = strings.Replace(body, `"actions":`, `"extra":true,"versions":{"helm":{},"sdk":{"current":"1.0"},"dotnet":{}},"actions":`, 1)
	client := statusClient(t, "/api/cli/v1/environments/"+statusEnvironmentUUID, body)
	result, err := client.GetEnvironment(statusEnvironmentUUID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Infrastructure.Status != "future" || result.Versions == nil || result.Versions.Sdk.Current == nil ||
		*result.Versions.Sdk.Current != "1.0" || result.Versions.Sdk.UpdateAvailable != nil || result.ProjectId != nil {
		t.Fatalf("unexpected status %+v", result)
	}
}

func TestEnvironmentStatus_InvalidUUID(t *testing.T) {
	client := environmentClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	for _, id := range []string{"", "dev", strings.ReplaceAll(statusProjectUUID, "-", ""), statusProjectUUID + "/extra"} {
		if _, err := client.GetProjectEnvironmentStatus(id); err == nil {
			t.Errorf("accepted project UUID %q", id)
		}
		if _, err := client.GetEnvironment(id); err == nil {
			t.Errorf("accepted environment UUID %q", id)
		}
	}
}

func TestEnvironmentStatus_InvalidResponse(t *testing.T) {
	for _, test := range []struct{ field, replacement string }{
		{`"environmentUuid"`, `"environmentUUID"`},
		{`"environmentUuid"`, `"environmentUuid":"` + statusProjectUUID + `","environmentUuid"`},
		{`"lifecycle"`, `"lifecycle":"deleting","lifecycle"`},
		{statusEnvironmentUUID, strings.ReplaceAll(statusEnvironmentUUID, "-", "")},
		{statusProjectUUID, "invalid"},
		{`"name":"Dev"`, `"name":null`},
		{`"status":"restricted"`, `"status":""`},
		{`"status":"unknown"`, ""},
		{`"available":false,`, ""},
		{`"actions":`, `"versions":{"sdk":{}},"actions":`},
	} {
		body := strings.Replace(restrictedStatus, test.field, test.replacement, 1)
		client := statusClient(t, "/api/cli/v1/environments/"+statusEnvironmentUUID, body)
		if _, err := client.GetEnvironment(statusEnvironmentUUID); err == nil {
			t.Errorf("accepted invalid %s", test.field)
		}
		client = statusClient(t, "/api/cli/v1/projects/"+statusProjectUUID+"/environment-status", strings.Replace(projectStatusJSON, restrictedStatus, body, 1))
		if _, err := client.GetProjectEnvironmentStatus(statusProjectUUID); err == nil {
			t.Errorf("accepted invalid nested %s", test.field)
		}
	}
	client := statusClient(t, "/api/cli/v1/environments/"+statusProjectUUID, restrictedStatus)
	if _, err := client.GetEnvironment(statusProjectUUID); err == nil {
		t.Error("accepted mismatched environment UUID")
	}
}

func TestGetProjectEnvironmentStatus_InvalidResponse(t *testing.T) {
	for _, body := range []string{
		strings.ReplaceAll(projectStatusJSON, statusProjectUUID, statusEnvironmentUUID),
		strings.Replace(projectStatusJSON, restrictedStatus, strings.Replace(restrictedStatus, statusProjectUUID, statusEnvironmentUUID, 1), 1),
		strings.Replace(projectStatusJSON, `"environments"`, `"other"`, 1),
		strings.Replace(projectStatusJSON, `"creationOptions"`, `"other"`, 1),
		strings.Replace(projectStatusJSON, `"availableCount":null,`, "", 1),
	} {
		client := statusClient(t, "/api/cli/v1/projects/"+statusProjectUUID+"/environment-status", body)
		if _, err := client.GetProjectEnvironmentStatus(statusProjectUUID); err == nil {
			t.Errorf("accepted invalid status %s", body)
		}
	}
}

func TestGetEnvironment_NotFound(t *testing.T) {
	client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"code":"ENVIRONMENT_NOT_FOUND","message":"private detail"}`)
	})
	_, err := client.GetEnvironment(statusEnvironmentUUID)
	var apiErr *CLIAPIError
	if !errors.As(err, &apiErr) || apiErr.Code != "ENVIRONMENT_NOT_FOUND" || strings.Contains(err.Error(), "private detail") {
		t.Fatalf("expected safe typed error, got %v", err)
	}
}

func TestGetProjectEnvironmentStatus_FreeOption(t *testing.T) {
	const available = `{"family":"free","optionId":"free-id","availableCount":1,"blockers":[],"waitlistEligible":false}`
	const occupant = `{"environmentUuid":"` + statusEnvironmentUUID + `","environmentId":"other-game-dev","name":"Dev",
		"projectUuid":"11111111-1111-4111-8111-111111111111","projectId":"other-game","state":"sleeping","portalUrl":"https://example.com/dev"}`
	const blocked = `{"family":"free","availableCount":0,"blockers":["user_quota"],"waitlistEligible":false,
		"quota":{"used":2,"limit":2,"occupants":[` + occupant + `]}}`
	get := func(t *testing.T, option string) (*GetProjectEnvironmentStatusResponse, error) {
		t.Helper()
		body := strings.TrimSuffix(projectStatusJSON, "}") + `,"freeOption":` + option + "}"
		return statusClient(t, "/api/cli/v1/projects/"+statusProjectUUID+"/environment-status", body).GetProjectEnvironmentStatus(statusProjectUUID)
	}
	for _, option := range []string{available, blocked, strings.Replace(blocked, occupant, "", 1)} {
		got, err := get(t, option)
		if err != nil || got.FreeOption == nil {
			t.Fatalf("expected free offer, got %v", err)
		}
		if option != available {
			q := got.FreeOption.Quota
			if q == nil || q.Used != 2 || q.Limit != 2 || len(q.Occupants) != strings.Count(option, occupant) {
				t.Fatalf("unexpected quota %+v", q)
			}
		}
	}
	for _, tc := range []struct{ name, option, field, replacement string }{
		{"null", available, available, "null"},
		{"family", available, `"free"`, `"development"`},
		{"duplicate count", available, `"availableCount":1`, `"availableCount":0,"availableCount":1`},
		{"missing count", available, `"availableCount":1,`, ""},
		{"negative count", available, `"availableCount":1`, `"availableCount":-1`},
		{"null blockers", available, "[]", "null"},
		{"invalid blocker", available, "[]", "[null]"},
		{"missing eligibility", available, `,"waitlistEligible":false`, ""},
		{"missing ID", available, `"optionId":"free-id",`, ""},
		{"blank ID", available, "free-id", " "},
		{"shared ID", available, "free-id", "dev"},
		{"missing used", blocked, `"used":2,`, ""},
		{"null limit", blocked, `"limit":2`, `"limit":null`},
		{"negative used", blocked, `"used":2`, `"used":-1`},
		{"invalid limit", blocked, `"limit":2`, `"limit":9007199254740992`},
		{"missing occupants", blocked, `"occupants"`, `"other"`},
		{"invalid UUID", blocked, statusEnvironmentUUID, strings.Repeat("0", 32)},
		{"missing state", blocked, `"state":"sleeping",`, ""},
		{"missing name", blocked, `"name":"Dev",`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := get(t, strings.Replace(tc.option, tc.field, tc.replacement, 1)); err == nil {
				t.Error("accepted invalid free offer")
			}
		})
	}
}
