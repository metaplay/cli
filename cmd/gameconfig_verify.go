/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"github.com/spf13/cobra"
)

// Check that the game config archives match a fresh build of the sources.
type gameConfigVerifyOpts struct {
	UsePositionalArgs
	gameConfigArchiveFlags
}

func init() {
	o := gameConfigVerifyOpts{}

	cmd := &cobra.Command{
		Use:   "verify [flags]",
		Short: "[preview] Check that the game config archives match the source files",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Build the game config from its source files and check that the existing static and
			shared archives match the result. Nothing is written. Use this in CI to catch
			archives that were not rebuilt after the sources changed.

			Exits with a non-zero code when an archive does not match or the build fails.

			The paths default to the 'gameConfig' section of metaplay-project.yaml. Paths given
			as flags are relative to the working directory. --shared replaces all of the
			configured shared archives.

			This command runs the project's game server:
			Backend/Server$ dotnet run -- --MetaplayGameConfig verify ...

			{Arguments}

			Related commands:
			- 'metaplay gameconfig build' rebuilds the archives.
		`),
		Example: renderExample(`
			# Check the archives configured in metaplay-project.yaml.
			metaplay gameconfig verify

			# Check a specific static archive.
			metaplay gameconfig verify --static Backend/Server/GameConfig/StaticGameConfig.mpa
		`),
	}

	gameConfigCmd.AddCommand(cmd)

	o.register(cmd.Flags(), "check")
}

func (o *gameConfigVerifyOpts) Prepare(cmd *cobra.Command, args []string) error {
	return nil
}

func (o *gameConfigVerifyOpts) Run(cmd *cobra.Command) error {
	return o.run(cmd.Context(), "verify", "Verify Game Config Archives", "✅ Game config archives match the sources")
}
