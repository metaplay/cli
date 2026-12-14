/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Publish a localization that is already in an environment.
type localizationPublishOpts struct {
	UsePositionalArgs

	argEnvironment string
	argID          string
}

func init() {
	o := localizationPublishOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")
	args.AddStringArgument(&o.argID, "ID", "ID of the localization to publish.")

	cmd := &cobra.Command{
		Use:   "publish ENVIRONMENT ID [flags]",
		Short: "[preview] Publish a localization",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Publish a localization in the target environment, making it the active localization.

			{Arguments}

			Related commands:
			- 'metaplay localization upload ENVIRONMENT FILE --publish' uploads and publishes in one step.
		`),
		Example: renderExample(`
			# Publish a localization in environment 'nimbly'.
			metaplay localization publish nimbly 03c44d2ee8f24bd-0-ef35666bc8a69033
		`),
	}
	localizationCmd.AddCommand(cmd)
}

func (o *localizationPublishOpts) Prepare(cmd *cobra.Command, args []string) error {
	return nil
}

func (o *localizationPublishOpts) Run(cmd *cobra.Command) error {
	ctx := cmd.Context()

	client, envConfig, err := resolveAdminAPIClient(ctx, o.argEnvironment)
	if err != nil {
		return err
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle("Publish Localization"))
	log.Info().Msg("")
	log.Info().Msgf("Localization: %s", styles.RenderTechnical(o.argID))
	log.Info().Msgf("Environment:  %s", styles.RenderTechnical(envConfig.Name))
	log.Info().Msg("")

	if err := client.PublishLocalization(ctx, o.argID); err != nil {
		return err
	}

	log.Info().Msgf("%s Published localization %s", styles.RenderSuccess("✅"), styles.RenderTechnical(o.argID))
	return nil
}
