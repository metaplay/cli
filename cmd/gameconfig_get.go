/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"fmt"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/adminapi"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Show the details of a game config in an environment.
type gameConfigGetOpts struct {
	UsePositionalArgs

	argEnvironment string
	argID          string
	flagFormat     string
}

func init() {
	o := gameConfigGetOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")
	args.AddStringArgumentOpt(&o.argID, "ID", "ID of the game config. Defaults to the active game config.")

	cmd := &cobra.Command{
		Use:   "get ENVIRONMENT [ID] [flags]",
		Short: "[preview] Show the details of a game config",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Show the details of a game config in the target environment.

			{Arguments}
		`),
		Example: renderExample(`
			# Show the active game config of environment 'nimbly'.
			metaplay gameconfig get nimbly

			# Show a specific game config.
			metaplay gameconfig get nimbly 03c44d2ee8f24bd-0-ef35666bc8a69033

			# Show the active game config in JSON format.
			metaplay gameconfig get nimbly --format=json
		`),
	}
	gameConfigCmd.AddCommand(cmd)

	cmd.Flags().StringVar(&o.flagFormat, "format", "text", "Output format: 'text' or 'json'")
}

func (o *gameConfigGetOpts) Prepare(cmd *cobra.Command, args []string) error {
	return validateFormat(o.flagFormat)
}

func (o *gameConfigGetOpts) Run(cmd *cobra.Command) error {
	redirectLogForJSON(o.flagFormat)

	client, envConfig, err := resolveAdminAPIClient(cmd.Context(), o.argEnvironment)
	if err != nil {
		return err
	}

	entries, err := client.ListGameConfigs(cmd.Context(), true)
	if err != nil {
		return err
	}
	var entry *adminapi.GameConfigOrLocalizationEntry
	if o.argID == "" {
		entry = findActiveEntry(entries)
		if entry == nil {
			return clierrors.Newf("Environment '%s' has no active game config", envConfig.Name).
				WithSuggestion(fmt.Sprintf("Upload and publish one with 'metaplay gameconfig upload %s FILE --publish'", envConfig.HumanID))
		}
	} else {
		entry = findEntryByID(entries, o.argID)
		if entry == nil {
			return clierrors.Newf("No game config with id '%s' in environment '%s'", o.argID, envConfig.Name).
				WithSuggestion(fmt.Sprintf("List the ids with 'metaplay gameconfig list %s --show-archived'", envConfig.HumanID))
		}
	}

	if o.flagFormat == formatJSON {
		return printJSON(entry.Raw)
	}

	log.Info().Msg("")
	for _, line := range renderEntryDetails(*entry) {
		log.Info().Msg(line)
	}
	return nil
}
