/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"os"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/spf13/cobra"
)

// Print the contents of a game config archive.
type gameConfigPrintOpts struct {
	UsePositionalArgs

	argArchive string
}

func init() {
	o := gameConfigPrintOpts{}

	args := o.Arguments()
	args.AddStringArgumentOpt(&o.argArchive, "ARCHIVE", "Path of the game config archive to print (default: the project's static archive).")

	cmd := &cobra.Command{
		Use:   "print [ARCHIVE] [flags]",
		Short: "[preview] Print the contents of a game config archive",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Print the contents of a game config archive. Without ARCHIVE, prints the project's
			static archive ('gameConfig.staticArchive' in metaplay-project.yaml, or its default).
			Only the shared config is printed. The server config and the experiment variant
			patches in a static archive are not.

			This command runs the project's game server:
			Backend/Server$ dotnet run -- --MetaplayGameConfig print --archive ARCHIVE

			{Arguments}

			Related commands:
			- 'metaplay gameconfig download ENVIRONMENT -o FILE' downloads an archive from an environment.
		`),
		Example: renderExample(`
			# Print the project's static archive.
			metaplay gameconfig print

			# Print an archive downloaded from an environment.
			metaplay gameconfig print active-config.mpa
		`),
	}

	gameConfigCmd.AddCommand(cmd)
}

func (o *gameConfigPrintOpts) Prepare(cmd *cobra.Command, args []string) error {
	return nil
}

func (o *gameConfigPrintOpts) Run(cmd *cobra.Command) error {
	project, err := resolveGameConfigProject("print")
	if err != nil {
		return err
	}

	archivePath, err := resolveGameConfigStaticArchive(project, o.argArchive)
	if err != nil {
		return err
	}
	if info, err := os.Stat(archivePath); err != nil || info.IsDir() {
		return clierrors.Newf("Game config archive '%s' does not exist", archivePath).
			WithSuggestion("Build it with 'metaplay gameconfig build', or give the path of an archive")
	}

	return runGameConfigServer(cmd.Context(), project, "print", gameConfigServerOptions{archive: archivePath})
}
