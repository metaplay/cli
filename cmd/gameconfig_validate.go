/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Build and validate the game config without writing anything.
type gameConfigValidateOpts struct {
	UsePositionalArgs

	flagSources string
}

func init() {
	o := gameConfigValidateOpts{}

	cmd := &cobra.Command{
		Use:   "validate [flags]",
		Short: "[preview] Build and validate the game config without writing any files",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Build the game config from its source files and validate it, without writing any
			archives.

			The source directory defaults to 'gameConfig.sourceDir' in metaplay-project.yaml.
			A --sources path is relative to the working directory.

			This command runs the project's game server:
			Backend/Server$ dotnet run -- --MetaplayGameConfig validate ...

			{Arguments}

			Related commands:
			- 'metaplay gameconfig build' builds and writes the archives.
		`),
		Example: renderExample(`
			# Validate the sources configured in metaplay-project.yaml.
			metaplay gameconfig validate

			# Validate another source directory.
			metaplay gameconfig validate --sources GameConfigSource
		`),
	}

	gameConfigCmd.AddCommand(cmd)

	flags := cmd.Flags()
	flags.StringVar(&o.flagSources, "sources", "", "Directory of the game config source files (default: 'gameConfig.sourceDir' in metaplay-project.yaml)")
}

func (o *gameConfigValidateOpts) Prepare(cmd *cobra.Command, args []string) error {
	return nil
}

func (o *gameConfigValidateOpts) Run(cmd *cobra.Command) error {
	project, err := resolveProject()
	if err != nil {
		return err
	}
	if err := requireGameConfigSdkVersion(project, "validate"); err != nil {
		return err
	}

	sourceDir, err := resolveGameConfigSourceDir(project, o.flagSources)
	if err != nil {
		return err
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle("Validate Game Config"))
	log.Info().Msg("")
	log.Info().Msgf("Sources: %s", styles.RenderTechnical(sourceDir))
	log.Info().Msg("")

	if err := runGameConfigServer(cmd.Context(), project, "validate", gameConfigServerOptions{sources: sourceDir}); err != nil {
		return err
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderSuccess("✅ Game config is valid"))
	return nil
}
