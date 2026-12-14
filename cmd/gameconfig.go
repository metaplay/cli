/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"fmt"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/spf13/cobra"
)

var gameConfigCmd = &cobra.Command{
	Use:   "gameconfig",
	Short: "[preview] Manage game configs in an environment",
	Long: renderLong(nil, `
		PREVIEW: These commands are in preview and subject to change!

		Manage game configs in an environment. The active game config is the one the game
		server and clients use. Publishing a game config makes it the active one.
	`),
}

func init() {
	rootCmd.AddCommand(gameConfigCmd)
}

const (
	rolloutNextLogin      = "next-login"
	rolloutForceReconnect = "force-reconnect"
)

// addRolloutFlag adds the --rollout flag of game config publishes.
func addRolloutFlag(cmd *cobra.Command, value *string) {
	cmd.Flags().StringVar(value, "rollout", rolloutNextLogin,
		"How connected clients get the published game config: 'next-login' (at their next login) or 'force-reconnect' (disconnect them now)")
}

// parseRolloutFlag returns whether the --rollout value disconnects the connected clients.
func parseRolloutFlag(value string) (bool, error) {
	switch value {
	case rolloutNextLogin:
		return false, nil
	case rolloutForceReconnect:
		return true, nil
	}
	return false, clierrors.NewUsageErrorf("Invalid --rollout %q", value).
		WithSuggestion(fmt.Sprintf("Use '%s' or '%s'", rolloutNextLogin, rolloutForceReconnect))
}
