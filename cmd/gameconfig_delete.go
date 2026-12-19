/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Delete game configs from an environment.
type gameConfigDeleteOpts struct {
	UsePositionalArgs

	argEnvironment string
	argIDs         []string
}

func init() {
	o := gameConfigDeleteOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")
	args.AddRepeatedStringArgument(&o.argIDs, "ID", "IDs of the game configs to delete.")

	cmd := &cobra.Command{
		Use:   "delete ENVIRONMENT ID [ID ...] [flags]",
		Short: "[preview] Delete game configs",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Permanently delete game configs from the target environment.

			{Arguments}

			Related commands:
			- 'metaplay gameconfig archive ENVIRONMENT ID' archives a game config, hiding it from the lists.
		`),
		Example: renderExample(`
			# Delete a game config from environment 'nimbly'.
			metaplay gameconfig delete nimbly 03c44d2ee8f24bd-0-ef35666bc8a69033
		`),
	}
	gameConfigCmd.AddCommand(cmd)
}

func (o *gameConfigDeleteOpts) Prepare(cmd *cobra.Command, args []string) error {
	return nil
}

func (o *gameConfigDeleteOpts) Run(cmd *cobra.Command) error {
	ctx := cmd.Context()

	client, _, err := resolveAdminAPIClient(ctx, o.argEnvironment)
	if err != nil {
		return err
	}

	for _, id := range o.argIDs {
		if err := client.DeleteGameConfig(ctx, id); err != nil {
			return err
		}
		log.Info().Msgf("%s Deleted game config %s", styles.RenderSuccess("✅"), styles.RenderTechnical(id))
	}
	return nil
}
