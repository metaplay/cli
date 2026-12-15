/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
)

func TestWriteEnvironmentOverview(t *testing.T) {
	enabled := styles.ColorEnabled()
	t.Cleanup(func() { styles.SetColorEnabled(enabled) })
	styles.SetColorEnabled(false)
	var project portalapi.GetProjectEnvironmentStatusResponse
	if err := json.Unmarshal([]byte(`{
 "projectId":"blue-game","projectUuid":"22222222-2222-4222-8222-222222222222",
 "environments":[
 {"name":"Dev","family":"development","size":"small","environmentUuid":"11111111-1111-4111-8111-111111111111","infrastructure":{"status":"ready"},"deployment":{"status":"absent"}},
 {"name":"Nap","family":"free","freeState":"sleeping","infrastructure":{"status":"ready"},"deployment":{"status":"unknown"}},
 {"name":"New","infrastructure":{"status":"creating"},"deployment":{"status":"absent"}},
 {"name":"Soon","freeState":"provisioning","infrastructure":{"status":"creating"},"deployment":{"status":"unknown"}},
 {"name":"Test","infrastructure":{"status":"restricted"},"deployment":{"status":"unknown"}}
 ]}`), &project); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := writeEnvironmentOverview(&b, &project, false, "text"); err != nil {
		t.Fatal(err)
	}
	want := []string{"Name Family Size Environment Server", "Dev development small ready absent", "Nap free - sleeping -", "New - - creating -", "Soon - - provisioning -", "Test - - restricted unknown", "Partial results."}
	lines := strings.Split(b.String(), "\n")
	for i, row := range want {
		if len(lines) <= i+1 || !strings.HasPrefix(strings.Join(strings.Fields(lines[i+1]), " "), row) {
			t.Fatalf("missing row %q in %s", row, b.String())
		}
	}
	b.Reset()
	if err := writeEnvironmentOverview(&b, &project, false, "json"); err != nil {
		t.Fatal(err)
	}
	var out environmentOverviewOutput
	if err := json.Unmarshal(b.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Partial || out.ProjectUUID != "22222222-2222-4222-8222-222222222222" || len(out.Environments) != 5 ||
		out.Environments[0].EnvironmentUUID != "11111111-1111-4111-8111-111111111111" || out.Environments[0].Partial ||
		out.Environments[1].Deployment.Status != "unknown" || out.Environments[1].Partial || out.Environments[3].Partial || !out.Environments[4].Partial {
		t.Fatal(b.String())
	}
}

func TestWriteEnvironmentInspection(t *testing.T) {
	var env portalapi.GetEnvironmentResponse
	if err := json.Unmarshal([]byte(`{
 "projectId":"blue-game","environmentId":"blue-game-dev","name":"Dev","stackDomain":"stack.example.com","portalUrl":"https://example.com/dev",
 "infrastructure":{"status":"ready"},"deployment":{"status":"ready","lastDeployedAt":"2026-03-01T10:00:00Z"},
 "versions":{"helm":{"current":"1","latest":"2","updateAvailable":true},"sdk":{"current":"3","latest":"4","updateAvailable":false},"dotnet":{"current":"8","latest":"9","updateAvailable":true}}
 }`), &env); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := writeEnvironmentInspection(&b, &env, nil, "text"); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"Portal", "Project ID: blue-game", "Infrastructure", "Stack domain: stack.example.com", "Verify that the environment ID and stack domain in metaplay-project.yaml", "Game server", "https://example.com/dev", "Last deployment: 2026-03-01T10:00:00Z", "Helm: 1 (update available to 2)", "SDK: 3\n", ".NET: 8 (update available to 9)", "metaplay get server-info blue-game-dev", "metaplay debug server-status blue-game-dev"} {
		if !strings.Contains(b.String(), part) {
			t.Fatalf("missing %q in %s", part, b.String())
		}
	}
	b.Reset()
	if err := writeEnvironmentInspection(&b, &env, &environmentDetailsOutput{}, "json"); err != nil {
		t.Fatal(err)
	}
	var out environmentInspectionOutput
	if err := json.Unmarshal(b.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Partial || out.Details == nil || out.Versions == nil || environmentValue(out.Versions.Helm.Latest) != "2" || out.Infrastructure.Status != "ready" || out.Deployment.Status != "ready" {
		t.Fatal(b.String())
	}
}

func TestAvailableEnvironmentOutput(t *testing.T) {
	var project portalapi.GetProjectEnvironmentStatusResponse
	if err := json.Unmarshal([]byte(`{
 "createEnvironment":{"available":true},
 "creationOptions":[
 {"family":"development","size":"small","optionId":"one","availableCount":2,"source":"subscription"},
 {"family":"development","size":"small","optionId":"one","availableCount":1},
 {"family":"development","size":"small","optionId":"two","availableCount":null},
 {"family":"development","size":"medium","optionId":"three","availableCount":0},
 {"family":"development","size":"large","optionId":"four","availableCount":1,"blockers":["planEnding"]}],
 "freeOption":{"family":"free","optionId":"sample","availableCount":1}
 }`), &project); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := writeEnvironmentOverview(&b, &project, true, "json"); err != nil {
		t.Fatal(err)
	}
	var out availableEnvironmentsOutput
	if err := json.Unmarshal(b.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Options) != 2 || out.Options[0].OptionID != "one" || out.Options[0].AvailableCount == nil || *out.Options[0].AvailableCount != 3 ||
		out.Options[1].OptionID != "two" || out.Options[1].AvailableCount != nil || strings.Contains(b.String(), "sample") ||
		len(out.Blockers) != 2 || strings.Contains(b.String(), "subscription") || strings.Contains(b.String(), `"environments"`) {
		t.Fatal(b.String())
	}
	b.Reset()
	project.FreeOption.Blockers = []portalapi.GetProjectEnvironmentStatusResponseFreeOptionBlockers{portalapi.VerifiedEmailRequired}
	project.CreateEnvironment.Available = false
	reason := portalapi.GetProjectEnvironmentStatusResponseCreateEnvironmentReasonPermissionRequired
	project.CreateEnvironment.Reason = &reason
	if err := writeEnvironmentOverview(&b, &project, true, "text"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "No environments available") || !strings.Contains(b.String(), "permission") || strings.Contains(b.String(), "free") || strings.Contains(b.String(), "email") {
		t.Fatal(b.String())
	}
}

func TestEnvironmentObservationErrors(t *testing.T) {
	for _, tc := range []struct {
		infra, server string
		partial       bool
	}{
		{"error", "ready", true},
		{"ready", "error", true},
		{"failed", "ready", false},
		{"ready", "failed", false},
	} {
		t.Run(tc.infra+"-"+tc.server, func(t *testing.T) {
			var project portalapi.GetProjectEnvironmentStatusResponse
			if err := json.Unmarshal([]byte(`{"environments":[{}]}`), &project); err != nil {
				t.Fatal(err)
			}
			project.Environments[0].Infrastructure.Status = portalapi.GetProjectEnvironmentStatusResponseEnvironmentsInfrastructureStatus(tc.infra)
			project.Environments[0].Deployment.Status = portalapi.GetProjectEnvironmentStatusResponseEnvironmentsDeploymentStatus(tc.server)
			var b bytes.Buffer
			if err := writeEnvironmentOverview(&b, &project, false, "json"); err != nil {
				t.Fatal(err)
			}
			var overview environmentOverviewOutput
			if err := json.Unmarshal(b.Bytes(), &overview); err != nil {
				t.Fatal(err)
			}
			if overview.Partial != tc.partial || len(overview.Environments) != 1 || overview.Environments[0].Partial != tc.partial || overview.Environments[0].Infrastructure.Status != tc.infra || overview.Environments[0].Deployment.Status != tc.server {
				t.Fatal(b.String())
			}
			b.Reset()
			var env portalapi.GetEnvironmentResponse
			env.Infrastructure.Status = portalapi.GetEnvironmentResponseInfrastructureStatus(tc.infra)
			env.Deployment.Status = portalapi.GetEnvironmentResponseDeploymentStatus(tc.server)
			if err := writeEnvironmentInspection(&b, &env, nil, "json"); err != nil {
				t.Fatal(err)
			}
			var detail environmentInspectionOutput
			if err := json.Unmarshal(b.Bytes(), &detail); err != nil {
				t.Fatal(err)
			}
			if detail.Partial != tc.partial || detail.Infrastructure.Status != tc.infra || detail.Deployment.Status != tc.server {
				t.Fatal(b.String())
			}
		})
	}
}

func TestEnvironmentWithoutServer(t *testing.T) {
	var env portalapi.GetEnvironmentResponse
	env.EnvironmentId = "blue-game-dev"
	env.Infrastructure.Status = "ready"
	env.Deployment.Status = "absent"
	var b bytes.Buffer
	if err := writeEnvironmentInspection(&b, &env, nil, "text"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "metaplay deploy server --help") || strings.Contains(b.String(), "server-info") || strings.Contains(b.String(), "server-status") {
		t.Fatal(b.String())
	}
}
