/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Archive game configs in an environment, or unarchive them.
type gameConfigArchiveOpts struct {
	UsePositionalArgs

	argEnvironment string
	argIDs         []string
	flagUndo       bool
}

func init() {
	o := gameConfigArchiveOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")
	args.AddRepeatedStringArgument(&o.argIDs, "ID", "IDs of the game configs to archive, or with --undo, to unarchive.")

	cmd := &cobra.Command{
		Use:   "archive ENVIRONMENT ID [ID ...] [flags]",
		Short: "[preview] Archive game configs",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Archive game configs in the target environment. Archived game configs are hidden
			from the lists unless --show-archived is given. With --undo, unarchive them.

			{Arguments}
		`),
		Example: renderExample(`
			# Archive a game config in environment 'nimbly'.
			metaplay gameconfig archive nimbly 03c44d2ee8f24bd-0-ef35666bc8a69033

			# Unarchive a game config.
			metaplay gameconfig archive nimbly 03c44d2ee8f24bd-0-ef35666bc8a69033 --undo
		`),
	}
	gameConfigCmd.AddCommand(cmd)

	cmd.Flags().BoolVar(&o.flagUndo, "undo", false, "Unarchive the game configs")
}

func (o *gameConfigArchiveOpts) Prepare(cmd *cobra.Command, args []string) error {
	return nil
}

func (o *gameConfigArchiveOpts) Run(cmd *cobra.Command) error {
	ctx := cmd.Context()

	client, _, err := resolveAdminAPIClient(ctx, o.argEnvironment)
	if err != nil {
		return err
	}

	if !o.flagUndo {
		if err := client.ArchiveGameConfigs(ctx, o.argIDs); err != nil {
			return err
		}
		for _, id := range o.argIDs {
			log.Info().Msgf("%s Archived game config %s", styles.RenderSuccess("✅"), styles.RenderTechnical(id))
		}
		return nil
	}

	for _, id := range o.argIDs {
		if err := client.UnarchiveGameConfig(ctx, id); err != nil {
			return err
		}
		log.Info().Msgf("%s Unarchived game config %s", styles.RenderSuccess("✅"), styles.RenderTechnical(id))
	}
	return nil
}
