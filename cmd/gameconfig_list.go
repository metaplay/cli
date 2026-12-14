/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// List the game configs in an environment.
type gameConfigListOpts struct {
	UsePositionalArgs

	argEnvironment   string
	flagShowArchived bool
	flagFormat       string
}

func init() {
	o := gameConfigListOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")

	cmd := &cobra.Command{
		Use:   "list ENVIRONMENT [flags]",
		Short: "[preview] List game configs",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			List the game configs in the target environment.

			{Arguments}
		`),
		Example: renderExample(`
			# List the game configs in environment 'nimbly'.
			metaplay gameconfig list nimbly

			# Include the archived game configs.
			metaplay gameconfig list nimbly --show-archived

			# List the game configs in JSON format.
			metaplay gameconfig list nimbly --format=json
		`),
	}
	gameConfigCmd.AddCommand(cmd)

	flags := cmd.Flags()
	flags.BoolVar(&o.flagShowArchived, "show-archived", false, "Include archived game configs")
	flags.StringVar(&o.flagFormat, "format", "text", "Output format: 'text' or 'json'")
}

func (o *gameConfigListOpts) Prepare(cmd *cobra.Command, args []string) error {
	return validateFormat(o.flagFormat)
}

func (o *gameConfigListOpts) Run(cmd *cobra.Command) error {
	redirectLogForJSON(o.flagFormat)

	client, _, err := resolveAdminAPIClient(cmd.Context(), o.argEnvironment)
	if err != nil {
		return err
	}

	entries, err := client.ListGameConfigs(cmd.Context(), o.flagShowArchived)
	if err != nil {
		return err
	}

	if o.flagFormat == formatJSON {
		return printEntriesJSON(entries)
	}

	log.Info().Msg("")
	if len(entries) == 0 {
		log.Info().Msg("No game configs found in the environment")
		return nil
	}
	for _, line := range renderEntryTable(entries) {
		log.Info().Msg(line)
	}
	return nil
}
