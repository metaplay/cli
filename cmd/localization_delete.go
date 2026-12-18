/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Delete localizations from an environment.
type localizationDeleteOpts struct {
	UsePositionalArgs

	argEnvironment string
	argIDs         []string
}

func init() {
	o := localizationDeleteOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")
	args.AddRepeatedStringArgument(&o.argIDs, "ID", "IDs of the localizations to delete.")

	cmd := &cobra.Command{
		Use:   "delete ENVIRONMENT ID [ID ...] [flags]",
		Short: "[preview] Delete localizations",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Permanently delete localizations from the target environment.

			{Arguments}

			Related commands:
			- 'metaplay localization archive ENVIRONMENT ID' archives a localization, hiding it from the lists.
		`),
		Example: renderExample(`
			# Delete a localization from environment 'nimbly'.
			metaplay localization delete nimbly 03c44d2ee8f24bd-0-ef35666bc8a69033
		`),
	}
	localizationCmd.AddCommand(cmd)
}

func (o *localizationDeleteOpts) Prepare(cmd *cobra.Command, args []string) error {
	return nil
}

func (o *localizationDeleteOpts) Run(cmd *cobra.Command) error {
	ctx := cmd.Context()

	client, _, err := resolveAdminAPIClient(ctx, o.argEnvironment)
	if err != nil {
		return err
	}

	for _, id := range o.argIDs {
		if err := client.DeleteLocalization(ctx, id); err != nil {
			return err
		}
		log.Info().Msgf("%s Deleted localization %s", styles.RenderSuccess("✅"), styles.RenderTechnical(id))
	}
	return nil
}
