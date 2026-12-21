/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"github.com/spf13/cobra"
)

var localizationCmd = &cobra.Command{
	Use:   "localization",
	Short: "[preview] Manage localizations in an environment",
	Long: renderLong(nil, `
		PREVIEW: These commands are in preview and subject to change!

		Manage localizations in an environment. The active localization is the one the game
		server and clients use. Publishing a localization makes it the active one.
	`),
}

func init() {
	rootCmd.AddCommand(localizationCmd)
}
