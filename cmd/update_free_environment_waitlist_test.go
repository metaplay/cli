/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"encoding/json"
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
	waitlistArgs   = "update free-env-waitlist "
	joinArgs       = "--join --project-uuid " + liveProject
	waitlistJoined = `{"signedUpAt":"2026-03-01T10:00:00Z"}`
	waitlistAbsent = `{"signedUpAt":null}`
)

func runWaitlist(t *testing.T, args, method string, status int, body string, exit int) string {
	t.Helper()
	var calls atomic.Int32
	lookup := strings.HasPrefix(args, "--join --project-id ") || strings.HasPrefix(args, "--join -p ")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		index := calls.Add(1)
		if r.Header.Get("Authorization") == "" {
			t.Error("missing authorization")
		}
		w.Header().Set("Content-Type", "application/json")
		if lookup && index == 1 {
			if r.Method != "GET" || r.RequestURI != "/api/cli/v1/projects" {
				t.Errorf("unexpected lookup %s %s", r.Method, r.RequestURI)
			}
			_, _ = io.WriteString(w, projectList)
			return
		}
		if method == "" || r.Method != method || r.RequestURI != "/api/cli/v1/free-environment-waitlist" {
			t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
			http.NotFound(w, r)
			return
		}
		want := ""
		if method == "PUT" {
			want = `{"projectUuid":"` + liveProject + `"}`
		}
		if data, err := io.ReadAll(r.Body); err != nil || string(data) != want {
			t.Errorf("unexpected body %s: %v", data, err)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	raw := executeEnvironmentCommand(t, server.URL, waitlistArgs+args, exit, false)
	var want int32
	if method != "" {
		want++
	}
	if lookup {
		want++
	}
	if calls.Load() != want {
		t.Errorf("got %d requests, want %d", calls.Load(), want)
	}
	if strings.Contains(raw, "private-value") || (strings.Contains(args, "--format=json") && !json.Valid([]byte(raw))) {
		t.Fatalf("unsafe or malformed output %s", raw)
	}
	return raw
}

func TestUpdateFreeEnvironmentWaitlist(t *testing.T) {
	cmd, _, err := updateCmd.Find([]string{"free-env-waitlist"})
	if err != nil || cmd == updateCmd || !cmd.Hidden {
		t.Fatal("expected a hidden waitlist command")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "metaplay-project.yaml")
	const config = "projectID: blue-game\n"
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, args, method, body, want string }{
		{"member", "--format=json", "GET", waitlistJoined, "metaplay update free-env-waitlist --leave"},
		{"member text", "", "GET", waitlistJoined, "metaplay update free-env-waitlist --leave"},
		{"absent", "", "GET", waitlistAbsent, "not on"},
		{"join", joinArgs + " --format=json", "PUT", waitlistJoined, "2026-03-01T10:00:00Z"},
		{"project ID", "--join --project-id blue-game", "PUT", waitlistJoined, "You joined"},
		{"verbose checkout", "--join -p " + dir + " --format=json --verbose", "PUT", waitlistJoined, "2026-03-01T10:00:00Z"},
		{"checkout", "--join -p " + dir, "PUT", waitlistJoined, "No environment was created"},
		{"leave", "--leave --format=json", "DELETE", waitlistAbsent, `"signedUpAt": null`},
		{"leave text", "--leave", "DELETE", waitlistAbsent, "You are no longer on"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := runWaitlist(t, tc.args, tc.method, 200, tc.body, 0)
			if !strings.Contains(raw, tc.want) || strings.Contains(raw, "--join") || (tc.body == waitlistAbsent && strings.Contains(raw, "--leave")) {
				t.Error(raw)
			}
		})
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != config {
		t.Errorf("checkout changed: %v", err)
	}
}

func TestWaitlistInvalidArguments(t *testing.T) {
	for _, args := range []string{"--verbose --join -p missing-path", "--join", joinArgs + " --leave", joinArgs + " --project-id blue-game", "--join --project-uuid invalid", "--leave --project-id blue-game", "join"} {
		raw := runWaitlist(t, args+" --format=json", "", 0, "", 2)
		if !strings.Contains(raw, "INVALID_ARGUMENT") {
			t.Error(raw)
		}
	}
}

func TestWaitlistFailure(t *testing.T) {
	for _, tc := range []struct {
		status     int
		code, hint string
	}{
		{409, "ACCOUNT_CONFLICT", "contact support"},
		{409, "FREE_CAPACITY_AVAILABLE", "create env --option free"},
		{409, "FREE_AVAILABILITY_CHANGED", "get env --available"},
		{409, "CREATION_OPTION_UNAVAILABLE", "not open for this project"},
		{409, "FREE_USER_QUOTA", "at your limit of free environments"},
		{403, "FREE_ORGANIZATION_ROLE_REQUIRED", "organization owner or administrator"},
		{503, "FREE_TEMPORARILY_UNAVAILABLE", "Try again later"},
		{503, "SERVICE_UNAVAILABLE", "Try again later"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			raw := runWaitlist(t, joinArgs+" --format=json", "PUT", tc.status, `{"code":"`+tc.code+`","message":"private-value"}`, 1)
			var result struct {
				Error environmentFailure `json:"error"`
			}
			if json.Unmarshal([]byte(raw), &result) != nil || result.Error.Code != tc.code || result.Error.NextStep == "" || !strings.Contains(raw, tc.hint) || strings.Contains(raw, "--join") {
				t.Error(raw)
			}
		})
	}
	raw := runWaitlist(t, "--leave --format=json", "DELETE", 502, "private-value", 1)
	// Each action names itself in its failure, and points to the status check.
	if !strings.Contains(raw, "Could not leave the free environment waitlist.") || !strings.Contains(raw, "'metaplay update free-env-waitlist'") {
		t.Error(raw)
	}
}
