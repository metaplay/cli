/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// List the localizations in an environment.
type localizationListOpts struct {
	UsePositionalArgs

	argEnvironment   string
	flagShowArchived bool
	flagFormat       string
}

func init() {
	o := localizationListOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")

	cmd := &cobra.Command{
		Use:   "list ENVIRONMENT [flags]",
		Short: "[preview] List localizations",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			List the localizations in the target environment.

			{Arguments}
		`),
		Example: renderExample(`
			# List the localizations in environment 'nimbly'.
			metaplay localization list nimbly

			# Include the archived localizations.
			metaplay localization list nimbly --show-archived

			# List the localizations in JSON format.
			metaplay localization list nimbly --format=json
		`),
	}
	localizationCmd.AddCommand(cmd)

	flags := cmd.Flags()
	flags.BoolVar(&o.flagShowArchived, "show-archived", false, "Include archived localizations")
	flags.StringVar(&o.flagFormat, "format", "text", "Output format: 'text' or 'json'")
}

func (o *localizationListOpts) Prepare(cmd *cobra.Command, args []string) error {
	return validateFormat(o.flagFormat)
}

func (o *localizationListOpts) Run(cmd *cobra.Command) error {
	redirectLogForJSON(o.flagFormat)

	client, _, err := resolveAdminAPIClient(cmd.Context(), o.argEnvironment)
	if err != nil {
		return err
	}

	entries, err := client.ListLocalizations(cmd.Context(), o.flagShowArchived)
	if err != nil {
		return err
	}

	if o.flagFormat == formatJSON {
		return printEntriesJSON(entries)
	}

	log.Info().Msg("")
	if len(entries) == 0 {
		log.Info().Msg("No localizations found in the environment")
		return nil
	}
	for _, line := range renderEntryTable(entries) {
		log.Info().Msg(line)
	}
	return nil
}
