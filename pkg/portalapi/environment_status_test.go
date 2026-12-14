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
	body = strings.Replace(body, `"actions":`, `"versions":{"helm":{},"sdk":{"current":"1.0"},"dotnet":{}},"actions":`, 1)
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
