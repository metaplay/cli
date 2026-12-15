//go:build linux

/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/metaplay/cli/pkg/common"
)

func TestDeleteEnvironmentTerminal(t *testing.T) {
	prompt := []createExchange{inspectDelete(allocationWithoutFamily("ready")), {"GET /api/cli/v1/projects", 200, projectList}}
	warning := []string{"Organization", "Games", "Project", "Blue (blue-game)", "Name", "Dev", "ID", "blue-game-dev", "Family", "free", "permanently", "data", "Type blue-game-dev"}
	for _, tc := range []struct {
		name, args, input string
		exit              int
		steps             []createExchange
		want              []string
	}{
		{"wrong ID even with yes", deleteByUUID, "yes", 0, prompt, append(warning, "canceled")},
		{"interrupt", "env " + liveEnv, "\x03", 130, prompt, append(warning, "Canceled.")},
		{"cancel", "env " + liveEnv, "", 0, prompt, append(warning, "canceled")},
		{"exact ID", "env " + liveEnv, "blue-game-dev", 0, append(prompt, acceptDelete()), append(warning, "Deletion requested.", "metaplay get env")},
		{"paid even with yes", deleteByUUID, "", 1, []createExchange{inspectDelete(liveRow)}, []string{"Only free environments can be deleted from the CLI.", "To remove this environment, contact project support.", "/projects/" + liveProject + "?tab=2"}},
		{"JSON requires yes", "env " + liveEnv + " --format=json", "blue-game-dev", 2, nil, []string{"INVALID_ARGUMENT", "--yes"}},
		{"ambiguous even with yes", "env Dev --yes --project-uuid " + liveProject, "", 1, []createExchange{ambiguousDeleteStatus()}, []string{"Several environments", "UUID"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useAuthProvider(t, time.Now().Add(time.Hour))
			url := deleteServer(t, tc.steps...)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cli := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestEnvironmentCommandProcess$", "--", "delete"}, strings.Fields(tc.args)...)...)
			cli.Dir = t.TempDir()
			cli.Env = append(os.Environ(), "METAPLAY_TEST_ENV_COMMAND=signed-in", common.PortalBaseURLEnvVar+"="+url, "METAPLAYCLI_STACKAPI_BASEURL="+url, "CI=", "GITHUB_ACTIONS=", "METAPLAYCLI_VERBOSE=")
			terminal, err := pty.Start(cli)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = terminal.Close() }()
			var transcript bytes.Buffer
			if tc.input == "\x03" {
				// Deliver Ctrl+C only once the command is waiting for confirmation.
				var buf [1024]byte
				for !strings.Contains(transcript.String(), "Type blue-game-dev") {
					n, err := terminal.Read(buf[:])
					transcript.Write(buf[:n])
					if err != nil {
						t.Fatalf("waiting for prompt: %v: %s", err, transcript.String())
					}
				}
			} else {
				tc.input += "\n"
			}
			if _, err := io.WriteString(terminal, tc.input); err != nil {
				t.Fatal(err)
			}
			// The final read on a Linux pseudo-terminal may return EIO.
			_, _ = transcript.ReadFrom(terminal)
			if err := cli.Wait(); cli.ProcessState == nil || cli.ProcessState.ExitCode() != tc.exit {
				t.Fatalf("%v: %s", err, transcript.String())
			}
			requireDeleteOutput(t, transcript.String(), tc.want...)
			if tc.name == "paid even with yes" {
				text := transcript.String()
				if strings.Contains(text, "Type blue-game-dev") || strings.Index(text, "/projects/") < strings.Index(text, "contact project support.") {
					t.Fatalf("unexpected refusal: %s", text)
				}
			}
			if entries, err := os.ReadDir(cli.Dir); err != nil || len(entries) != 0 {
				t.Errorf("checkout changed: %v", err)
			}
		})
	}
}
