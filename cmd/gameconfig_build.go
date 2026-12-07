/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"github.com/spf13/cobra"
)

// Build the game config archives from the source files.
type gameConfigBuildOpts struct {
	UsePositionalArgs
	gameConfigArchiveFlags
}

func init() {
	o := gameConfigBuildOpts{}

	cmd := &cobra.Command{
		Use:   "build [flags]",
		Short: "[preview] Build the game config archives from the source files",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Build the game config from its source files and write the static (server) archive
			and the shared (client) archives.

			The paths default to the 'gameConfig' section of metaplay-project.yaml. Paths given
			as flags are relative to the working directory. --shared replaces all of the
			configured shared archives.

			This command runs the project's game server:
			Backend/Server$ dotnet run -- --MetaplayGameConfig build ...

			{Arguments}

			Related commands:
			- 'metaplay gameconfig validate' checks the sources without writing anything.
			- 'metaplay gameconfig verify' checks that the archives match the sources.
			- 'metaplay gameconfig publish ENVIRONMENT' publishes the built archive to an environment.
		`),
		Example: renderExample(`
			# Build the archives to the locations in metaplay-project.yaml.
			metaplay gameconfig build

			# Build from another source directory.
			metaplay gameconfig build --sources GameConfigSource

			# Write the shared archive to two locations.
			metaplay gameconfig build --shared Client/SharedGameConfig.mpa --shared WebClient/SharedGameConfig.mpa
		`),
	}

	gameConfigCmd.AddCommand(cmd)

	o.register(cmd.Flags(), "write")
}

func (o *gameConfigBuildOpts) Prepare(cmd *cobra.Command, args []string) error {
	return nil
}

func (o *gameConfigBuildOpts) Run(cmd *cobra.Command) error {
	return o.run(cmd.Context(), "build", "Build Game Config", "✅ Game config archives built")
}
