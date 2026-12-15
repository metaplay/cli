/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	createPath   = "/api/cli/v1/projects/" + liveProject + "/environments"
	newEnv       = "33333333-3333-4333-8333-333333333333"
	acceptedEnv  = `{"status":"accepted","environmentUuid":"` + newEnv + `","environmentId":"blue-game-qa","name":"QA","portalUrl":"https://example.com/qa"}`
	projectList  = `{"organizations":[{"name":"Games","role":"admin","projects":[{"projectId":"blue-game","projectUuid":"` + liveProject + `","name":"Blue","tier":"pre-launch"}]}]}`
	createFlags  = " --option-id small-option --name QA --yes"
	createByUUID = "env --project-uuid " + liveProject
)

type createExchange struct {
	request string
	status  int
	body    string
}

func runCreateEnvironment(t *testing.T, args string, exit int, exchanges ...createExchange) string {
	t.Helper()
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		request := r.Method + " " + r.RequestURI
		if len(exchanges) == 0 || request != exchanges[0].request || r.Header.Get("Authorization") == "" {
			t.Errorf("unexpected or unauthenticated request %s", request)
			http.NotFound(w, r)
			return
		}
		reply := exchanges[0]
		exchanges = exchanges[1:]
		if r.Method == http.MethodPost {
			body, err := io.ReadAll(r.Body)
			var got map[string]string
			if err != nil || json.Unmarshal(body, &got) != nil || !maps.Equal(got, map[string]string{"optionId": "small-option", "name": "QA"}) {
				t.Errorf("unexpected create request %s: %v", body, err)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(reply.status)
		_, _ = io.WriteString(w, reply.body)
	}))
	defer server.Close()
	raw := executeEnvironmentCommand(t, server.URL, "create "+args+" --format=json", exit, false)
	mu.Lock()
	defer mu.Unlock()
	if len(exchanges) > 0 {
		t.Errorf("missing request %s", exchanges[0].request)
	}
	if !json.Valid([]byte(raw)) || strings.Contains(raw, "private-value") {
		t.Fatalf("expected one safe JSON document, got %s", raw)
	}
	return raw
}

type createFailureDetails struct {
	ProjectUUID string
	Reconciled  *bool
	Candidates  []string
}

func checkCreateFailure(t *testing.T, raw, code string) createFailureDetails {
	t.Helper()
	var result struct {
		Error struct {
			Code, Message, NextStep string
			Details                 createFailureDetails
		}
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil || result.Error.Code != code || result.Error.Message == "" || result.Error.NextStep == "" {
		t.Fatalf("expected %s with recovery instructions, got %s", code, raw)
	}
	return result.Error.Details
}

func createCheckout(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "metaplay-project.yaml")
	const config = "projectID: blue-game\nenvironments: []\n"
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if data, err := os.ReadFile(path); err != nil || string(data) != config {
			t.Errorf("project configuration changed: %q, %v", data, err)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
			t.Errorf("checkout changed: %v, %v", entries, err)
		}
	})
	return dir
}

func TestCreateEnvironmentAccepted(t *testing.T) {
	for _, target := range []string{createByUUID, "environment --project-id blue-game", "env --project"} {
		t.Run(target, func(t *testing.T) {
			var exchanges []createExchange
			if target != createByUUID {
				exchanges = append(exchanges, createExchange{"GET /api/cli/v1/projects", 200, projectList})
			}
			if target == "env --project" {
				target += " " + createCheckout(t)
			}
			exchanges = append(exchanges, createExchange{"GET " + statusPath, 200, liveOverview}, createExchange{"POST " + createPath, 202, acceptedEnv})
			raw := runCreateEnvironment(t, target+createFlags, 0, exchanges...)
			var got map[string]string
			want := map[string]string{
				"status": "accepted", "projectUuid": liveProject, "environmentUuid": newEnv,
				"environmentId": "blue-game-qa", "name": "QA", "portalUrl": "https://example.com/qa",
				"inspectCommand": "metaplay get env " + newEnv, "syncCommand": "metaplay update project-environments",
			}
			if err := json.Unmarshal([]byte(raw), &got); err != nil || !maps.Equal(got, want) {
				t.Fatalf("unexpected acknowledgment %s", raw)
			}
		})
	}
}

func TestCreateEnvironmentUsage(t *testing.T) {
	for _, args := range []string{
		"env" + createFlags,
		createByUUID + " --option-id small-option --name QA",
		createByUUID + " --option-id small-option --yes",
		createByUUID + " --option-id small-option --name --help --yes",
		createByUUID + " --option-id small-option --name -h --yes",
		createByUUID + " --name QA --yes",
		createByUUID + createFlags + " extra",
		createByUUID + createFlags + " --unknown",
		createByUUID + createFlags + " --option-id other",
	} {
		t.Run(args, func(t *testing.T) {
			checkCreateFailure(t, runCreateEnvironment(t, args, 2), "INVALID_ARGUMENT")
		})
	}
}

func TestCreateEnvironmentRefused(t *testing.T) {
	for _, tc := range []struct{ name, status, code string }{
		{"option absent", strings.Replace(liveOverview, "small-option", "different-option", 1), "OPTION_UNAVAILABLE"},
		{"capacity exhausted", strings.Replace(liveOverview, `"availableCount":2`, `"availableCount":0`, 1), "OPTION_UNAVAILABLE"},
		{"name taken", strings.Replace(liveOverview, `"Dev"`, `"QA"`, 1), "NAME_CONFLICT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := runCreateEnvironment(t, createByUUID+createFlags, 1, createExchange{"GET " + statusPath, 200, tc.status})
			checkCreateFailure(t, raw, tc.code)
		})
	}
	for _, tc := range []struct{ portalCode, code string }{
		{"CREATION_OPTION_UNAVAILABLE", "OPTION_UNAVAILABLE"},
		{"ENVIRONMENT_NAME_TAKEN", "NAME_CONFLICT"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			raw := runCreateEnvironment(t, "environment --project "+createCheckout(t)+createFlags, 1,
				createExchange{"GET /api/cli/v1/projects", 200, projectList},
				createExchange{"GET " + statusPath, 200, liveOverview},
				createExchange{"POST " + createPath, 409, `{"code":"` + tc.portalCode + `","message":"private-value"}`})
			checkCreateFailure(t, raw, tc.code)
		})
	}
}

func TestCreateEnvironmentUncertain(t *testing.T) {
	const other = "44444444-4444-4444-8444-444444444444"
	qa := strings.NewReplacer(liveEnv, newEnv, "blue-game-dev", "blue-game-qa", `"Dev"`, `"QA"`).Replace(liveRow)
	another := strings.NewReplacer(newEnv, other, "blue-game-qa", "blue-game-qa2").Replace(qa)
	status := func(rows string) commandFixture {
		return commandFixture{200, strings.Replace(liveOverview, liveRow, rows, 1)}
	}
	for _, tc := range []struct {
		name  string
		reply commandFixture
		after commandFixture
		want  []string
	}{
		{"status unavailable", commandFixture{502, "private-value"}, commandFixture{503, "private-value"}, []string{}},
		{"none", commandFixture{502, "private-value"}, status(liveRow), []string{}},
		{"one", commandFixture{202, `{"status":"accepted"}`}, status(liveRow + "," + qa), []string{newEnv}},
		{"multiple", commandFixture{502, "private-value"}, status(liveRow + "," + qa + "," + another), []string{newEnv, other}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := runCreateEnvironment(t, createByUUID+createFlags, 1,
				createExchange{"GET " + statusPath, 200, liveOverview},
				createExchange{"POST " + createPath, tc.reply.status, tc.reply.body},
				createExchange{"GET " + statusPath, tc.after.status, tc.after.body})
			details := checkCreateFailure(t, raw, "CREATION_UNCERTAIN")
			if details.ProjectUUID != liveProject || details.Reconciled == nil || *details.Reconciled != (tc.after.status == 200) {
				t.Fatalf("unexpected reconciliation details in %s", raw)
			}
			got := details.Candidates
			slices.Sort(got)
			if got == nil || !slices.Equal(got, tc.want) {
				t.Fatalf("expected candidate UUIDs %v in %s", tc.want, raw)
			}
		})
	}
}
