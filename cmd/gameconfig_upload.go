/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"github.com/metaplay/cli/pkg/adminapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Upload a game config archive to an environment, without publishing it.
type gameConfigUploadOpts struct {
	UsePositionalArgs

	argEnvironment  string
	argFile         string
	flagName        string
	flagDescription string
}

func init() {
	o := gameConfigUploadOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")
	args.AddStringArgumentOpt(&o.argFile, "FILE", "Path of the static game config archive to upload (default: the project's static archive).")

	cmd := &cobra.Command{
		Use:   "upload ENVIRONMENT [FILE] [flags]",
		Short: "[preview] Upload a game config archive to an environment without publishing it",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Upload a static game config archive to the target environment, without publishing
			it. Publish it later with 'metaplay gameconfig publish ENVIRONMENT --id ID' or from
			the LiveOps Dashboard. Prints the id of the uploaded game config.

			Without FILE, uploads the project's static archive ('gameConfig.staticArchive' in
			metaplay-project.yaml, or its default).

			The game server's game config policy can forbid uploads from tools.

			{Arguments}

			Related commands:
			- 'metaplay gameconfig build' builds the archive.
			- 'metaplay gameconfig publish ENVIRONMENT' uploads and publishes in one step.
		`),
		Example: renderExample(`
			# Upload the project's static archive to environment 'nimbly'.
			metaplay gameconfig upload nimbly

			# Upload an archive with a name and a description.
			metaplay gameconfig upload nimbly StaticGameConfig.mpa --name "Summer event" --description "Balance changes"
		`),
	}

	gameConfigCmd.AddCommand(cmd)

	flags := cmd.Flags()
	flags.StringVar(&o.flagName, "name", "", "Name of the game config")
	flags.StringVar(&o.flagDescription, "description", "", "Description of the game config")
}

func (o *gameConfigUploadOpts) Prepare(cmd *cobra.Command, args []string) error {
	return nil
}

func (o *gameConfigUploadOpts) Run(cmd *cobra.Command) error {
	ctx := cmd.Context()

	project, err := tryResolveProject()
	if err != nil {
		return err
	}

	archivePath, err := resolveGameConfigUploadFile(project, o.argFile)
	if err != nil {
		return err
	}
	archive, err := readGameConfigArchive(archivePath)
	if err != nil {
		return err
	}

	client, envConfig, err := resolveAdminAPIClient(ctx, project, o.argEnvironment)
	if err != nil {
		return err
	}

	policy, err := client.FetchToolingPolicy(ctx)
	if err != nil {
		return err
	}
	if err := checkToolingPolicy(policy.GameConfig, toolingOpUpload, gameConfigToolingResource); err != nil {
		return err
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle("Upload Game Config"))
	log.Info().Msg("")
	log.Info().Msgf("Archive:     %s", styles.RenderTechnical(archivePath))
	log.Info().Msgf("Environment: %s", styles.RenderTechnical(envConfig.Name))
	log.Info().Msg("")

	id, err := client.UploadGameConfig(ctx, archive, adminapi.GameConfigUploadParams{
		Name:        o.flagName,
		Description: o.flagDescription,
	})
	if err != nil {
		return err
	}

	log.Info().Msgf("%s Uploaded game config %s", styles.RenderSuccess("✅"), styles.RenderTechnical(id))
	return nil
}
