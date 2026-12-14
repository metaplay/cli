/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"testing"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/adminapi"
	"github.com/spf13/cobra"
)

func TestGameConfigRollout(t *testing.T) {
	requireUsageError := func(t *testing.T, err error) {
		t.Helper()
		cliErr, ok := clierrors.AsCLIError(err)
		if !ok || !cliErr.IsUsageError() {
			t.Errorf("got %v, want a usage error", err)
		}
	}

	t.Run("upload --rollout needs --publish", func(t *testing.T) {
		prepare := func(args ...string) (*gameConfigUploadOpts, error) {
			o := &gameConfigUploadOpts{flagFormat: formatText}
			cmd := &cobra.Command{}
			cmd.Flags().BoolVar(&o.flagPublish, "publish", false, "")
			addRolloutFlag(cmd, &o.flagRollout)
			if err := cmd.Flags().Parse(args); err != nil {
				t.Fatalf("failed to parse %v: %v", args, err)
			}
			return o, o.Prepare(cmd, nil)
		}

		for _, args := range [][]string{{"--rollout=next-login"}, {"--rollout=force-reconnect"}} {
			_, err := prepare(args...)
			requireUsageError(t, err)
		}
		if o, err := prepare(); err != nil || o.kickClients {
			t.Errorf("no flags: got kickClients %v, error %v", o.kickClients, err)
		}
		if o, err := prepare("--publish", "--rollout=force-reconnect"); err != nil || !o.kickClients {
			t.Errorf("--publish --rollout=force-reconnect: got kickClients %v, error %v", o.kickClients, err)
		}
	})

	t.Run("publish", func(t *testing.T) {
		requireUsageError(t, (&gameConfigPublishOpts{flagRollout: "now"}).Prepare(nil, nil))
		for value, wantKick := range map[string]bool{rolloutNextLogin: false, rolloutForceReconnect: true} {
			o := &gameConfigPublishOpts{flagRollout: value}
			if err := o.Prepare(nil, nil); err != nil || o.kickClients != wantKick {
				t.Errorf("--rollout=%s: got kickClients %v, error %v", value, o.kickClients, err)
			}
		}
	})
}

func TestRenderPublishBlockingError(t *testing.T) {
	tests := []struct {
		blockingErr adminapi.PublishBlockingError
		want        string
	}{
		{adminapi.PublishBlockingError{ErrorType: "BlockingMessages"}, "BlockingMessages"},
		{adminapi.PublishBlockingError{ErrorType: "StringException", FullException: "System.Exception: boom\n   at X"}, "StringException: System.Exception: boom"},
		{adminapi.PublishBlockingError{ErrorType: "Exception", Message: "boom", FullException: "System.Exception: boom\n   at X"}, "Exception: boom"},
	}
	for _, test := range tests {
		if got := renderPublishBlockingError(test.blockingErr); got != test.want {
			t.Errorf("renderPublishBlockingError(%+v) = %q, want %q", test.blockingErr, got, test.want)
		}
	}
}
