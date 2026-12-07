/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"encoding/json"
	"time"

	"github.com/metaplay/cli/pkg/adminapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// List the game configs in an environment.
type gameConfigListOpts struct {
	UsePositionalArgs

	argEnvironment   string
	flagShowArchived bool
}

func init() {
	o := gameConfigListOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")

	cmd := &cobra.Command{
		Use:   "list ENVIRONMENT [flags]",
		Short: "[preview] List the game configs in an environment",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			List the game configs in the target environment. The active game config is marked
			with '*'.

			{Arguments}

			Related commands:
			- 'metaplay gameconfig download ENVIRONMENT ID -o FILE' downloads a game config.
			- 'metaplay gameconfig publish ENVIRONMENT --id ID' publishes a listed game config.
		`),
		Example: renderExample(`
			# List the game configs in environment 'nimbly'.
			metaplay gameconfig list nimbly

			# Include the archived game configs.
			metaplay gameconfig list nimbly --show-archived
		`),
	}

	gameConfigCmd.AddCommand(cmd)

	flags := cmd.Flags()
	flags.BoolVar(&o.flagShowArchived, "show-archived", false, "Include archived game configs")
}

func (o *gameConfigListOpts) Prepare(cmd *cobra.Command, args []string) error {
	return nil
}

func (o *gameConfigListOpts) Run(cmd *cobra.Command) error {
	project, err := tryResolveProject()
	if err != nil {
		return err
	}

	client, _, err := resolveAdminAPIClient(cmd.Context(), project, o.argEnvironment)
	if err != nil {
		return err
	}

	entries, err := client.ListGameConfigs(cmd.Context(), o.flagShowArchived)
	if err != nil {
		return err
	}

	log.Info().Msg("")
	if len(entries) == 0 {
		log.Info().Msg("No game configs found in the environment")
		return nil
	}
	for _, line := range renderGameConfigTable(entries) {
		log.Info().Msg(line)
	}
	return nil
}

// renderGameConfigTable lays out the game configs as a text table, marking the active one.
func renderGameConfigTable(entries []adminapi.GameConfigEntry) []string {
	columns := []textColumn{
		{heading: " ", style: styles.RenderSuccess},
		{heading: "ID", style: styles.RenderTechnical},
		{heading: "NAME"},
		{heading: "STATUS"},
		{heading: "BUILT"},
		{heading: "PUBLISHED"},
	}
	rows := make([][]string, len(entries))
	for ndx, entry := range entries {
		marker := ""
		if entry.IsActive {
			marker = "*"
		}
		status := rawJSONText(entry.BestEffortStatus)
		if entry.IsArchived {
			status += " (archived)"
		}
		rows[ndx] = []string{
			marker,
			entry.ID,
			orDash(entry.Name),
			status,
			rawJSONTime(entry.BuildStartedAt),
			rawJSONTime(entry.PublishedAt),
		}
	}
	return renderTextTable(columns, rows)
}

// rawJSONText returns a raw JSON value as text: strings without quotes, null or missing as '-',
// and anything else as is.
func rawJSONText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "-"
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return orDash(str)
	}
	return string(raw)
}

// rawJSONTime returns a raw JSON timestamp as local time, or as text if it is not an RFC 3339
// timestamp.
func rawJSONTime(raw json.RawMessage) string {
	text := rawJSONText(raw)
	if t, err := time.Parse(time.RFC3339Nano, text); err == nil {
		return t.Local().Format("2006-01-02 15:04:05")
	}
	return text
}

func orDash(str string) string {
	if str == "" {
		return "-"
	}
	return str
}
