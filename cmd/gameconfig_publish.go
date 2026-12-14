/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Publish a game config that is already in an environment.
type gameConfigPublishOpts struct {
	UsePositionalArgs

	argEnvironment string
	argID          string
	flagRollout    string

	kickClients bool
}

func init() {
	o := gameConfigPublishOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")
	args.AddStringArgument(&o.argID, "ID", "ID of the game config to publish.")

	cmd := &cobra.Command{
		Use:   "publish ENVIRONMENT ID [flags]",
		Short: "[preview] Publish a game config",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Publish a game config in the target environment, making it the active game config.

			{Arguments}

			Related commands:
			- 'metaplay gameconfig upload ENVIRONMENT FILE --publish' uploads and publishes in one step.
		`),
		Example: renderExample(`
			# Publish a game config in environment 'nimbly'.
			metaplay gameconfig publish nimbly 03c44d2ee8f24bd-0-ef35666bc8a69033

			# Publish, disconnecting the connected clients.
			metaplay gameconfig publish nimbly 03c44d2ee8f24bd-0-ef35666bc8a69033 --rollout=force-reconnect
		`),
	}
	gameConfigCmd.AddCommand(cmd)

	addRolloutFlag(cmd, &o.flagRollout)
}

func (o *gameConfigPublishOpts) Prepare(cmd *cobra.Command, args []string) error {
	var err error
	o.kickClients, err = parseRolloutFlag(o.flagRollout)
	return err
}

func (o *gameConfigPublishOpts) Run(cmd *cobra.Command) error {
	ctx := cmd.Context()

	client, envConfig, err := resolveAdminAPIClient(ctx, o.argEnvironment)
	if err != nil {
		return err
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle("Publish Game Config"))
	log.Info().Msg("")
	log.Info().Msgf("Game Config:  %s", styles.RenderTechnical(o.argID))
	log.Info().Msgf("Environment:  %s", styles.RenderTechnical(envConfig.Name))
	log.Info().Msgf("Rollout:      %s", styles.RenderTechnical(o.flagRollout))
	log.Info().Msg("")

	if err := client.PublishGameConfig(ctx, o.argID, o.kickClients); err != nil {
		return err
	}

	log.Info().Msgf("%s Published game config %s", styles.RenderSuccess("✅"), styles.RenderTechnical(o.argID))
	return nil
}
