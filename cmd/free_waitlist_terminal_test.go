//go:build linux

/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/metaplay/cli/pkg/common"
)

func TestFreeWaitlistTerminal(t *testing.T) {
	useAuthProvider(t, time.Now().Add(time.Hour))
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		steps := []createExchange{
			{"GET " + statusPath, 200, withFreeOption(freeOffer)},
			{"POST " + createPath, 409, `{"code":"FREE_SHARED_CAPACITY","message":"full","details":{"field":"optionId","waitlistEligible":true}}`},
			{"GET /api/cli/v1/free-environment-waitlist", 200, waitlistAbsent},
			{"PUT /api/cli/v1/free-environment-waitlist", 200, waitlistJoined},
		}
		i := int(calls.Add(1)) - 1
		if i >= len(steps) || r.Method+" "+r.RequestURI != steps[i].request {
			t.Errorf("unexpected request %d %s %s", i, r.Method, r.RequestURI)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(steps[i].status)
		_, _ = io.WriteString(w, steps[i].body)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cli := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEnvironmentCommandProcess$", "--", "create", "env", "--project-uuid", liveProject, "--option", "free", "--name", "QA", "--yes")
	cli.Dir = t.TempDir()
	cli.Env = append(os.Environ(), "METAPLAY_TEST_ENV_COMMAND=signed-in", common.PortalBaseURLEnvVar+"="+server.URL, "CI=", "GITHUB_ACTIONS=", "METAPLAYCLI_VERBOSE=")
	terminal, err := pty.Start(cli)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = terminal.Close() }()
	if _, err := io.WriteString(terminal, "yes\n"); err != nil {
		t.Fatal(err)
	}
	// Closing the child end of a pseudo-terminal may result in EIO after its final bytes.
	data, _ := io.ReadAll(terminal)
	if err := cli.Wait(); err == nil || cli.ProcessState.ExitCode() != 1 || calls.Load() != 4 {
		t.Fatalf("%v, %d calls: %s", err, calls.Load(), data)
	}
	for _, part := range []string{"[y/N] ", "You joined the free environment waitlist.", "No environment was created", "--leave"} {
		if !strings.Contains(string(data), part) {
			t.Fatalf("missing %q in %s", part, data)
		}
	}
	if entries, err := os.ReadDir(cli.Dir); err != nil || len(entries) != 0 {
		t.Errorf("checkout changed: %v", err)
	}
}

func TestInterruptFreeWaitlistPrompt(t *testing.T) {
	master, terminal, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = master.Close(); _ = terminal.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- confirmFreeWaitlist(ctx, terminal) }()
	time.AfterFunc(50*time.Millisecond, cancel)
	select {
	case accepted := <-done:
		if accepted {
			t.Fatal("interruption approved signup")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("interrupt did not unblock confirmation")
	}
}
