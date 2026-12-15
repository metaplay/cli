/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	deleteByUUID   = "env " + liveEnv + " --yes"
	deleteAccepted = `{"status":"accepted","environmentUuid":"` + liveEnv + `","environmentId":"blue-game-dev","name":"Dev","portalUrl":"https://example.com/env","state":"acknowledged","releasedAt":null}`
)

func deleteRow(state string) string {
	return strings.Replace(liveRow, `"family":"development"`, `"family":"free","freeState":"`+state+`"`, 1)
}

// A hosted free allocation may report running before its infrastructure is ready.
func allocationWithoutFamily(infrastructure string) string {
	return strings.NewReplacer(`"family":"free",`, "", `"ready"`, `"`+infrastructure+`"`).Replace(deleteRow("running"))
}

func teardownRow(step string) string {
	return strings.Replace(deleteRow("tearing_down"), `"lifecycle":"active"`, `"lifecycle":"pending-removal","freeTeardown":"`+step+`"`, 1)
}

func teardownInfrastructure(step, status string) string {
	return strings.Replace(teardownRow(step), `"ready"`, `"`+status+`"`, 1)
}

func conflictingRelease() string {
	return strings.Replace(teardownRow("acknowledged"), "tearing_down", "released", 1)
}

func inspectDelete(row string) createExchange {
	return createExchange{"GET " + inspectPath, 200, row}
}

func acceptDelete() createExchange {
	return createExchange{"DELETE " + inspectPath, 202, deleteAccepted}
}

// The entire request sequence is part of the safety check, including requests
// that must never follow a refusal or an uncertain result.
func deleteServer(t *testing.T, steps ...createExchange) string {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		if i >= len(steps) || r.Method+" "+r.RequestURI != steps[i].request || r.Header.Get("Authorization") == "" || r.ContentLength != 0 {
			t.Errorf("unexpected request %d: %s %s", i, r.Method, r.RequestURI)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(steps[i].status)
		_, _ = io.WriteString(w, steps[i].body)
	}))
	t.Cleanup(func() {
		server.Close()
		if got := int(calls.Load()); got != len(steps) {
			t.Errorf("got %d requests, expected %d", got, len(steps))
		}
	})
	return server.URL
}

func runDeleteJSON(t *testing.T, args string, exit int, steps ...createExchange) string {
	t.Helper()
	raw := executeEnvironmentCommand(t, deleteServer(t, steps...), "delete "+args+" --format=json", exit, false)
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(raw)); err != nil || strings.Contains(raw, "private-value") {
		t.Fatalf("expected one safe JSON document, got %s", raw)
	}
	return buf.String()
}

func requireDeleteOutput(t *testing.T, raw string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(raw, s) {
			t.Errorf("missing %q in %s", s, raw)
		}
	}
}

func TestDeleteEnvironmentUsage(t *testing.T) {
	command, _, err := rootCmd.Find([]string{"delete", "env"})
	if err != nil || !command.Hidden || command.Name() != "environment" {
		t.Fatalf("expected hidden environment command: %v", err)
	}
	for _, args := range []string{"env --yes", "environment " + liveEnv, "env " + liveEnv + " --yes=false", deleteByUUID + " extra", deleteByUUID + " --project-uuid invalid", deleteByUUID + " --unknown"} {
		t.Run(args, func(t *testing.T) {
			checkCreateFailure(t, runDeleteJSON(t, args, 2), "INVALID_ARGUMENT")
		})
	}
	executeEnvironmentCommand(t, deleteServer(t), "delete env "+liveEnv, 2, false)
}

func ambiguousDeleteStatus() createExchange {
	overview := strings.Replace(liveOverview, liveRow, deleteRow("running"), 1)
	second := strings.NewReplacer(liveEnv, newEnv, "blue-game-dev", "blue-game-other", `"Dev"`, `"DEV"`).Replace(deleteRow("running"))
	ambiguous := strings.Replace(overview, deleteRow("running"), deleteRow("running")+","+second, 1)
	return createExchange{"GET " + statusPath, 200, ambiguous}
}

func TestDeleteEnvironmentUnreadableAliases(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("metaplay-project.yaml", []byte("projectID: blue-game\nenvironments: [sandbox"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, selector := range [][2]string{{liveProject, ""}, {"", "blue-game"}} {
		_, err := resolveEnvironmentTarget(t.Context(), nil, selector[0], selector[1], "sandbox", true)
		failure, ok := errors.AsType[*environmentSelectionError](err)
		if !ok || failure.Code != "project_file_unreadable" || !strings.Contains(failure.NextStep, "UUID") {
			t.Fatalf("expected alias verification failure, got %v", err)
		}
	}
}

func TestDeleteEnvironmentSelectors(t *testing.T) {
	// There is no free creation offer. An existing environment can still be removed.
	overview := strings.Replace(liveOverview, liveRow, deleteRow("running"), 1)
	lookup := `{"environments":[` + strings.TrimSuffix(deleteRow("running"), "}") + `,"createdAt":"2026-03-01","url":"","envDomain":""}]}`
	projects := createExchange{"GET /api/cli/v1/projects", 200, projectList}
	status := createExchange{"GET " + statusPath, 200, overview}
	dir := t.TempDir()
	const config = "projectID: blue-game\nenvironments:\n  - humanId: blue-game-dev\n    stackDomain: test.example\n    aliases: [sandbox]\n"
	path := filepath.Join(dir, "metaplay-project.yaml")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args  string
		steps []createExchange
	}{
		{"env blue-game-dev", []createExchange{{"GET /api/cli/v1/environments?environmentId=blue-game-dev", 200, lookup}}},
		{"environment blue-game-dev --project-id blue-game", []createExchange{projects, status}},
		{"env Dev --project-uuid " + liveProject, []createExchange{status}},
		{"env sandbox --project " + dir, []createExchange{projects, status}},
	} {
		raw := runDeleteJSON(t, tc.args+" --yes", 0, append(tc.steps, inspectDelete(deleteRow("running")), acceptDelete())...)
		requireDeleteOutput(t, raw, `"status":"accepted"`, `"state":"acknowledged"`, `"environmentUuid":"`+liveEnv+`"`, `"projectUuid":"`+liveProject+`"`, `"inspectCommand":"metaplay get env `+liveEnv+`"`, `"syncCommand":"metaplay update project-environments"`)
		requireDeleteOutput(t, raw, `"releasedAt":null`, "quota", "metaplay get env --available --project-id blue-game")
		if strings.Contains(raw, `"released"`) {
			t.Fatal(raw)
		}
	}
	other := strings.NewReplacer(liveEnv, newEnv, "blue-game-dev", "blue-game-other", `"Dev"`, `"Sandbox"`).Replace(deleteRow("running"))
	collision := strings.Replace(overview, deleteRow("running"), deleteRow("running")+","+other, 1)
	checkCreateFailure(t, runDeleteJSON(t, "env Sandbox --project "+dir+" --yes", 1, projects, createExchange{"GET " + statusPath, 200, collision}), "AMBIGUOUS_ENVIRONMENT")
	checkCreateFailure(t, runDeleteJSON(t, "env Sandbox --project "+dir+" --yes", 1, projects, status), "ENVIRONMENT_NOT_FOUND")
	checkCreateFailure(t, runDeleteJSON(t, "env sandbox --project "+dir+" --yes", 1, projects, createExchange{"GET " + statusPath, 200, strings.Replace(overview, "test.example", "other.example", 1)}), "STALE_ALIAS")
	checkCreateFailure(t, runDeleteJSON(t, "env Dev --project-uuid "+liveProject+" --yes", 1, ambiguousDeleteStatus()), "AMBIGUOUS_ENVIRONMENT")
	checkCreateFailure(t, runDeleteJSON(t, deleteByUUID+" --project-uuid "+newEnv, 1, inspectDelete(deleteRow("running"))), "PROJECT_MISMATCH")
	checkCreateFailure(t, runDeleteJSON(t, "env Dev --project-uuid "+liveProject+" --yes", 1, status, inspectDelete(strings.Replace(deleteRow("running"), `"Dev"`, `"Other"`, 1))), "ENVIRONMENT_CHANGED")
	if data, err := os.ReadFile(path); err != nil || string(data) != config {
		t.Errorf("project configuration changed: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("checkout changed: %v", err)
	}
}

func TestDeleteEnvironmentRefused(t *testing.T) {
	checkCreateFailure(t, runDeleteJSON(t, deleteByUUID, 1, createExchange{"GET " + inspectPath, 404, `{"code":"ENVIRONMENT_NOT_FOUND","message":"private-value"}`}), "ENVIRONMENT_NOT_FOUND")
	for _, tc := range []struct{ name, row, code string }{
		{"conflicting duplicate state", strings.Replace(deleteRow("running"), `"freeState":"running"`, `"freeState":"provisioning","freeState":"running"`, 1), "PORTAL_ERROR"},
		{"conflicting release", conflictingRelease(), "ENVIRONMENT_READINESS_UNKNOWN"},
		{"awaiting stack report", teardownRow("awaiting_stack_report"), "ENVIRONMENT_REMOVAL_REQUIRES_SUPPORT"},
		{"failed", allocationWithoutFamily("failed"), "ENVIRONMENT_REMOVAL_REQUIRES_SUPPORT"},
		{"destroying", allocationWithoutFamily("destroying"), "ENVIRONMENT_REMOVAL_REQUIRES_SUPPORT"},
		{"destroying failed", allocationWithoutFamily("destroying-failed"), "ENVIRONMENT_REMOVAL_REQUIRES_SUPPORT"},
		{"creating without family", allocationWithoutFamily("creating"), "ENVIRONMENT_PROVISIONING"},
		{"retryable but unknown", strings.Replace(teardownRow("retryable"), `"ready"`, `"unknown"`, 1), "ENVIRONMENT_READINESS_UNKNOWN"},
		{"conflicting family", strings.Replace(deleteRow("running"), `"family":"free"`, `"family":"development"`, 1), "ENVIRONMENT_REMOVAL_REQUIRES_SUPPORT"},
		{"missing free state", strings.Replace(liveRow, `"family":"development"`, `"family":"free"`, 1), "ENVIRONMENT_READINESS_UNKNOWN"},
		{"paid", liveRow, "ENVIRONMENT_REMOVAL_REQUIRES_SUPPORT"},
		{"manual", teardownRow("support_required"), "ENVIRONMENT_REMOVAL_REQUIRES_SUPPORT"},
		{"provisioning", deleteRow("provisioning"), "ENVIRONMENT_PROVISIONING"},
		{"unknown", strings.Replace(deleteRow("running"), `"ready"`, `"unknown"`, 1), "ENVIRONMENT_READINESS_UNKNOWN"},
		{"wrong UUID", strings.Replace(deleteRow("running"), liveEnv, newEnv, 1), "PORTAL_ERROR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := runDeleteJSON(t, deleteByUUID, 1, inspectDelete(tc.row))
			checkCreateFailure(t, raw, tc.code)
			if tc.code == "ENVIRONMENT_REMOVAL_REQUIRES_SUPPORT" {
				requireDeleteOutput(t, raw, `"supportUrl":`, "/projects/"+liveProject+"?tab=2")
				if tc.name == "paid" {
					requireDeleteOutput(t, raw, `"message":"Only free environments can be deleted from the CLI."`, `"nextStep":"To remove this environment, contact project support."`)
				} else {
					requireDeleteOutput(t, raw, `"message":"This environment requires manual removal."`)
				}
			}
		})
	}
}

func TestDeleteEnvironmentOutcomes(t *testing.T) {
	for _, row := range []string{teardownRow("sending"), teardownRow("acknowledged"), teardownInfrastructure("sending", "not-provisioned"), teardownInfrastructure("acknowledged", "destroying"), strings.Replace(teardownInfrastructure("acknowledged", "not-provisioned"), "pending-removal", "active", 1)} {
		raw := runDeleteJSON(t, deleteByUUID, 0, inspectDelete(row))
		requireDeleteOutput(t, raw, `"status":"pending"`, "metaplay get env "+liveEnv, "metaplay get env --available --project-id blue-game")
	}
	const timestamp = "2026-03-01T10:00:00Z"
	released := strings.Replace(deleteAccepted, `"acknowledged","releasedAt":null`, `"released","releasedAt":"`+timestamp+`"`, 1)
	for _, row := range []string{deleteRow("sleeping"), teardownInfrastructure("acknowledged", "not-provisioned"), teardownInfrastructure("retryable", "not-provisioned")} {
		raw := runDeleteJSON(t, deleteByUUID, 0, inspectDelete(row), createExchange{"DELETE " + inspectPath, 202, released})
		requireDeleteOutput(t, raw, `"state":"released"`, `"releasedAt":"`+timestamp+`"`, "metaplay update project-environments")
	}
	raw := runDeleteJSON(t, deleteByUUID, 0, inspectDelete(teardownRow("retryable")), acceptDelete())
	requireDeleteOutput(t, raw, `"status":"accepted"`)
	for _, tc := range []struct {
		name       string
		status     int
		body, code string
	}{
		{"retryable", 503, `{"code":"ENVIRONMENT_REMOVAL_RETRYABLE","message":"private-value"}`, "ENVIRONMENT_REMOVAL_RETRYABLE"},
		{"forbidden", 403, `{"code":"FORBIDDEN","message":"private-value","supportUrl":"https://untrusted.example/private-value"}`, "FORBIDDEN"},
		{"gateway", 502, "private-value", "DELETION_UNCERTAIN"},
		{"wrong UUID", 202, strings.Replace(deleteAccepted, liveEnv, newEnv, 1), "DELETION_UNCERTAIN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := runDeleteJSON(t, deleteByUUID, 1, inspectDelete(deleteRow("running")), createExchange{"DELETE " + inspectPath, tc.status, tc.body})
			checkCreateFailure(t, raw, tc.code)
			if tc.code == "ENVIRONMENT_REMOVAL_RETRYABLE" {
				requireDeleteOutput(t, raw, "metaplay delete env "+liveEnv)
			}
			requireDeleteOutput(t, raw, "metaplay get env "+liveEnv)
		})
	}
}

func TestDeleteEnvironmentText(t *testing.T) {
	const inspect = "Check progress with metaplay get env " + liveEnv
	for _, tc := range []struct {
		name          string
		steps         []createExchange
		message, hint string
	}{
		{"accepted", []createExchange{inspectDelete(allocationWithoutFamily("ready")), acceptDelete()}, "Deletion requested. The free slot is still in use.", inspect},
		{"pending", []createExchange{inspectDelete(teardownRow("sending"))}, "Deletion is already in progress. The free slot is still in use.", inspect},
		{"released", []createExchange{inspectDelete(strings.Replace(deleteRow("released"), "active", "archived", 1))}, "Environment deleted. The free slot has been released.", "In your project directory, run metaplay update project-environments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := executeEnvironmentCommand(t, deleteServer(t, tc.steps...), "delete "+deleteByUUID, 0, false)
			if want := "\n" + tc.message + "\n  " + tc.hint + "\n\n"; raw != want {
				t.Fatalf("got %q, want %q", raw, want)
			}
		})
	}
}

func TestDeleteEnvironmentInspection(t *testing.T) {
	overview := strings.Replace(liveOverview, liveRow, teardownRow("sending"), 1)
	raw := runEnvironmentCommand(t, "env --project-uuid "+liveProject+" --format=json", map[string]commandFixture{statusPath: {200, overview}}, 0, false)
	var result struct {
		Environments []struct{ FreeTeardown string }
	}
	if json.Unmarshal([]byte(raw), &result) != nil || len(result.Environments) != 1 || result.Environments[0].FreeTeardown != "sending" {
		t.Fatal(raw)
	}
	for _, tc := range []struct{ step, guidance string }{
		{"awaiting_stack_report", "/projects/" + liveProject + "?tab=2"},
		{"acknowledged", "metaplay get env " + liveEnv},
		{"retryable", "metaplay delete env " + liveEnv},
		{"support_required", "/projects/" + liveProject + "?tab=2"},
	} {
		t.Run(tc.step, func(t *testing.T) {
			replies := map[string]commandFixture{inspectPath: {200, teardownRow(tc.step)}}
			raw := runEnvironmentCommand(t, "env "+liveEnv+" --format=json", replies, 0, false)
			var got struct{ FreeTeardown, NextStep, SupportURL string }
			if json.Unmarshal([]byte(raw), &got) != nil || got.FreeTeardown != tc.step || got.NextStep == "" || !strings.Contains(got.NextStep+got.SupportURL, tc.guidance) {
				t.Fatal(raw)
			}
			text := runEnvironmentCommand(t, "env "+liveEnv, replies, 0, false)
			requireDeleteOutput(t, text, "Removal", tc.guidance)
			if strings.Contains(text, "metaplay deploy") || strings.Contains(text, "--yes") {
				t.Fatalf("unsafe next step: %s", text)
			}
		})
	}
}

func TestDeleteEnvironmentReleaseInspection(t *testing.T) {
	for _, tc := range []struct{ name, row, guidance string }{
		{"retry after absence", teardownInfrastructure("retryable", "not-provisioned"), "metaplay delete env " + liveEnv},
		{"verify absence", teardownInfrastructure("acknowledged", "not-provisioned"), "metaplay delete env " + liveEnv},
		{"conflicting release", conflictingRelease(), "metaplay get env " + liveEnv},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, flags := range []string{"", " --format=json"} {
				raw := runEnvironmentCommand(t, "env "+liveEnv+flags, map[string]commandFixture{inspectPath: {200, tc.row}}, 0, false)
				requireDeleteOutput(t, raw, tc.guidance)
				if strings.Contains(raw, "may request removal again") != (tc.name == "retry after absence") {
					t.Fatalf("incorrect retry warning: %s", raw)
				}
				if strings.Contains(raw, "update project-environments") || strings.Contains(raw, "--yes") {
					t.Fatalf("unsafe guidance: %s", raw)
				}
			}
		})
	}
}
