/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"os"
	"path/filepath"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/adminapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Upload a game config archive to an environment, and optionally publish it.
type gameConfigUploadOpts struct {
	UsePositionalArgs

	argEnvironment  string
	argFile         string
	flagName        string
	flagDescription string
	flagPublish     bool
	flagFormat      string
	flagRollout     string

	kickClients bool
}

func init() {
	o := gameConfigUploadOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")
	args.AddStringArgument(&o.argFile, "FILE", "Path of the game config archive to upload.")

	cmd := &cobra.Command{
		Use:   "upload ENVIRONMENT FILE [flags]",
		Short: "[preview] Upload a game config archive",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Upload a game config archive to the target environment.

			With --publish, also publish the uploaded game config, making it the active game
			config. If the publish fails, the uploaded game config is removed.

			{Arguments}
		`),
		Example: renderExample(`
			# Upload a game config archive to environment 'nimbly'.
			metaplay gameconfig upload nimbly StaticGameConfig.mpa

			# Upload with a name and a description.
			metaplay gameconfig upload nimbly StaticGameConfig.mpa --name "Summer event" --description "Balance changes"

			# Upload and publish.
			metaplay gameconfig upload nimbly StaticGameConfig.mpa --publish

			# Upload and publish, disconnecting the connected clients.
			metaplay gameconfig upload nimbly StaticGameConfig.mpa --publish --rollout=force-reconnect

			# Upload and print the result in JSON format.
			metaplay gameconfig upload nimbly StaticGameConfig.mpa --format=json
		`),
	}
	gameConfigCmd.AddCommand(cmd)

	flags := cmd.Flags()
	flags.StringVar(&o.flagName, "name", "", "Name of the game config")
	flags.StringVar(&o.flagDescription, "description", "", "Description of the game config")
	flags.BoolVar(&o.flagPublish, "publish", false, "Publish the uploaded game config, making it the active one")
	flags.StringVar(&o.flagFormat, "format", "text", "Output format: 'text' or 'json'")
	addRolloutFlag(cmd, &o.flagRollout)
}

func (o *gameConfigUploadOpts) Prepare(cmd *cobra.Command, args []string) error {
	if err := validateFormat(o.flagFormat); err != nil {
		return err
	}
	var err error
	o.kickClients, err = parseRolloutFlag(o.flagRollout)
	if err != nil {
		return err
	}
	if cmd.Flags().Changed("rollout") && !o.flagPublish {
		return clierrors.NewUsageError("--rollout needs --publish").
			WithSuggestion("Add --publish, or leave out --rollout")
	}
	return nil
}

func (o *gameConfigUploadOpts) Run(cmd *cobra.Command) error {
	redirectLogForJSON(o.flagFormat)

	ctx := cmd.Context()

	archivePath, err := filepath.Abs(o.argFile)
	if err != nil {
		return clierrors.Wrapf(err, "Failed to resolve path '%s'", o.argFile)
	}
	archive, err := os.ReadFile(archivePath)
	if err != nil {
		return clierrors.Wrapf(err, "Failed to read game config archive '%s'", archivePath)
	}

	client, envConfig, err := resolveAdminAPIClient(ctx, o.argEnvironment)
	if err != nil {
		return err
	}

	title := "Upload Game Config"
	if o.flagPublish {
		title = "Upload and Publish Game Config"
	}
	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle(title))
	log.Info().Msg("")
	log.Info().Msgf("Archive:      %s", styles.RenderTechnical(archivePath))
	log.Info().Msgf("Environment:  %s", styles.RenderTechnical(envConfig.Name))
	if o.flagPublish {
		log.Info().Msgf("Rollout:      %s", styles.RenderTechnical(o.flagRollout))
	}
	log.Info().Msg("")

	id, err := client.UploadGameConfig(ctx, archive, adminapi.GameConfigUploadParams{
		Name:                 o.flagName,
		Description:          o.flagDescription,
		Publish:              o.flagPublish,
		KickConnectedClients: o.kickClients,
	})
	if err != nil {
		return err
	}

	if o.flagPublish {
		log.Info().Msgf("%s Uploaded and published game config %s", styles.RenderSuccess("✅"), styles.RenderTechnical(id))
	} else {
		log.Info().Msgf("%s Uploaded game config %s", styles.RenderSuccess("✅"), styles.RenderTechnical(id))
	}

	if o.flagFormat == formatJSON {
		return printJSON(map[string]string{"id": id})
	}
	return nil
}
