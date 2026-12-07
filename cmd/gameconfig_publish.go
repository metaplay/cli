/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/adminapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Publish a game config in an environment, either by uploading an archive or by id.
type gameConfigPublishOpts struct {
	UsePositionalArgs

	argEnvironment  string
	argFile         string
	flagID          string
	flagName        string
	flagDescription string
	flagKickClients bool
	flagYes         bool
}

func init() {
	o := gameConfigPublishOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")
	args.AddStringArgumentOpt(&o.argFile, "FILE", "Path of the static game config archive to publish (default: the project's static archive). Cannot be used with --id.")

	cmd := &cobra.Command{
		Use:   "publish ENVIRONMENT [FILE | --id ID] [flags]",
		Short: "[preview] Publish a game config in an environment",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Publish a game config in the target environment, making it the active game config.

			Without --id, uploads a static game config archive and publishes it. Without FILE,
			publishes the project's static archive ('gameConfig.staticArchive' in
			metaplay-project.yaml, or its default). The publish replaces the active game config
			without checking whether it changed since the archive was built.

			With --id, publishes a game config that is already in the environment, for example one
			uploaded with 'metaplay gameconfig upload'.

			The game server's game config policy can forbid publishing from tools, and can require
			a confirmation. If the server reports no policy, publishing always asks. --yes gives
			the confirmation, and is required in non-interactive mode.

			{Arguments}

			Related commands:
			- 'metaplay gameconfig build' builds the archive.
			- 'metaplay gameconfig list ENVIRONMENT' lists the game configs and their ids.
		`),
		Example: renderExample(`
			# Publish the project's static archive in environment 'nimbly'.
			metaplay gameconfig publish nimbly

			# Publish an archive with a name, without asking for confirmation.
			metaplay gameconfig publish nimbly StaticGameConfig.mpa --name "Summer event" --yes

			# Publish a game config that was uploaded earlier, by the id that upload or list printed.
			metaplay gameconfig publish nimbly --id CONFIG_ID

			# Publish and disconnect the connected clients, so that they reconnect with the new game config.
			metaplay gameconfig publish nimbly --kick-clients
		`),
	}

	gameConfigCmd.AddCommand(cmd)

	flags := cmd.Flags()
	flags.StringVar(&o.flagID, "id", "", "Id of a game config in the environment to publish, instead of uploading FILE")
	flags.StringVar(&o.flagName, "name", "", "Name of the game config (not with --id)")
	flags.StringVar(&o.flagDescription, "description", "", "Description of the game config (not with --id)")
	flags.BoolVar(&o.flagKickClients, "kick-clients", false, "Disconnect the connected clients after publishing")
	flags.BoolVar(&o.flagYes, "yes", false, "Confirm the publish without asking")
}

func (o *gameConfigPublishOpts) Prepare(cmd *cobra.Command, args []string) error {
	if o.flagID != "" && o.argFile != "" {
		return clierrors.NewUsageError("FILE and --id cannot be used together").
			WithSuggestion("Give FILE to upload and publish an archive, or --id to publish a game config already in the environment")
	}
	if o.flagID != "" && (o.flagName != "" || o.flagDescription != "") {
		return clierrors.NewUsageError("--name and --description cannot be used with --id").
			WithSuggestion("They apply only when uploading an archive")
	}
	return nil
}

func (o *gameConfigPublishOpts) Run(cmd *cobra.Command) error {
	ctx := cmd.Context()

	project, err := tryResolveProject()
	if err != nil {
		return err
	}

	// Read the archive first, to not ask for a confirmation of something that cannot be done.
	var archivePath string
	var archive []byte
	if o.flagID == "" {
		if archivePath, err = resolveGameConfigUploadFile(project, o.argFile); err != nil {
			return err
		}
		if archive, err = readGameConfigArchive(archivePath); err != nil {
			return err
		}
	}

	client, envConfig, err := resolveAdminAPIClient(ctx, project, o.argEnvironment)
	if err != nil {
		return err
	}

	tooling, err := client.FetchToolingPolicy(ctx)
	if err != nil {
		return err
	}
	policy := tooling.GameConfig
	op := toolingOpPublish
	if o.flagID != "" {
		op = toolingOpPublishByID
	}
	if err := checkToolingPolicy(policy, op, gameConfigToolingResource); err != nil {
		return err
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle("Publish Game Config"))
	log.Info().Msg("")
	if o.flagID != "" {
		log.Info().Msgf("Game config:  %s", styles.RenderTechnical(o.flagID))
	} else {
		log.Info().Msgf("Archive:      %s", styles.RenderTechnical(archivePath))
	}
	log.Info().Msgf("Environment:  %s", styles.RenderTechnical(envConfig.Name))
	kickClients := "no"
	if o.flagKickClients {
		kickClients = "yes"
	}
	log.Info().Msgf("Kick clients: %s", styles.RenderTechnical(kickClients))
	log.Info().Msg("")

	confirmed, err := confirmToolingPublish(toolingPublishPrompt(policy, gameConfigToolingResource, envConfig.Name), gameConfigToolingResource, o.flagYes, tui.IsInteractiveMode(), askConfirmDefaultNo(ctx))
	if err != nil {
		return err
	}
	if !confirmed {
		log.Info().Msg("Publish canceled.")
		return nil
	}

	id := o.flagID
	if id != "" {
		err = client.PublishGameConfigByID(ctx, id, o.flagKickClients)
	} else {
		id, err = client.UploadGameConfig(ctx, archive, adminapi.GameConfigUploadParams{
			Name:                 o.flagName,
			Description:          o.flagDescription,
			Publish:              true,
			KickConnectedClients: o.flagKickClients,
		})
	}
	if err != nil {
		return err
	}

	log.Info().Msgf("%s Published game config %s", styles.RenderSuccess("✅"), styles.RenderTechnical(id))
	return nil
}
