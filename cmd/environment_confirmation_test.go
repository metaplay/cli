/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/portalapi"
)

func TestCreateEnvironmentPipedConfirmation(t *testing.T) {
	input, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = input.Close() }()
	if _, err := writer.WriteString("1\nQA\ny\n"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	stdin, interactive := os.Stdin, tui.IsInteractiveMode()
	t.Cleanup(func() { os.Stdin = stdin; tui.SetInteractiveMode(interactive) })
	os.Stdin = input
	tui.SetInteractiveMode(true)
	cmd := &cobra.Command{Use: "environment"}
	o := createEnvironmentOpts{}
	o.register(cmd)
	if err := o.Prepare(cmd, nil); !clierrors.IsUsageError(err) {
		t.Fatalf("expected usage error, got %v", err)
	}
}

func TestCreateEnvironmentLostPrompt(t *testing.T) {
	pipeReader, pipeWriter := io.Pipe()
	if err := pipeReader.Close(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pipeWriter.Close() }()
	_, _, err := readEnvironmentCreation(strings.NewReader("yes\n"), pipeWriter, nil, creationChoiceStatus(t), "", "a", "QA", false, true)
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("confirmation without a visible prompt: %v", err)
	}
}

func TestCreateEnvironmentInterruptedAfterSubmission(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var posts, reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST " + createPath:
			posts.Add(1)
			cancel()
			w.WriteHeader(502)
		case "GET " + statusPath:
			reads.Add(1)
			_, _ = io.WriteString(w, liveOverview)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer server.Close()
	old := common.PortalBaseURL
	t.Cleanup(func() { common.PortalBaseURL = old })
	common.PortalBaseURL = server.URL
	client := portalapi.NewClient(&auth.TokenSet{AccessToken: "test"})
	_, err := client.CreateProjectEnvironment(ctx, liveProject, portalapi.CreateProjectEnvironmentJSONRequestBody{Name: "QA", OptionId: "small-option"})
	if !errors.Is(err, portalapi.ErrEnvironmentCreationUncertain) {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	cmd.SetContext(ctx)
	var output bytes.Buffer
	cmd.SetOut(&output)
	err = reconcileEnvironmentCreation(cmd, "json", client, creationTarget{UUID: liveProject, ID: "blue-game"}, "QA", err)
	if err == nil || !strings.Contains(output.String(), "CREATION_UNCERTAIN") || posts.Load() != 1 || reads.Load() != 1 {
		t.Fatalf("got %s, %d POSTs and %d reads", output.String(), posts.Load(), reads.Load())
	}
}

// People read what happened and how long it takes, not the protocol's word for it.
func TestCreationReceiptText(t *testing.T) {
	var receipt portalapi.CreateProjectEnvironmentResponse
	if err := json.Unmarshal([]byte(acceptedEnv), &receipt); err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	var output bytes.Buffer
	cmd.SetOut(&output)
	if err := writeCreationReceipt(cmd, "text", creationTarget{UUID: liveProject, ID: "blue-game", Name: "Blue Game"}, &receipt); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"Environment provisioning started\n", "This can take 10–15 minutes.", "Name:    QA", "ID:      blue-game-qa", "Project: Blue Game (blue-game)", "metaplay get env blue-game-qa", "metaplay update project-environments"} {
		if !strings.Contains(output.String(), part) {
			t.Errorf("missing %q in %s", part, output.String())
		}
	}
	if strings.Contains(output.String(), "accepted") {
		t.Errorf("protocol status shown to people in %s", output.String())
	}
}
