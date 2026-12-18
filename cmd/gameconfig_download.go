/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/adminapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Download the archive of a game config from an environment.
type gameConfigDownloadOpts struct {
	UsePositionalArgs

	argEnvironment string
	argID          string
	flagOutput     string
}

func init() {
	o := gameConfigDownloadOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")
	args.AddStringArgumentOpt(&o.argID, "ID", "ID of the game config. Defaults to the active game config.")

	cmd := &cobra.Command{
		Use:   "download ENVIRONMENT [ID] -o FILE [flags]",
		Short: "[preview] Download a game config archive",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Download the archive of a game config in the target environment.

			{Arguments}
		`),
		Example: renderExample(`
			# Download the active game config of environment 'nimbly'.
			metaplay gameconfig download nimbly -o StaticGameConfig.mpa

			# Download a specific game config.
			metaplay gameconfig download nimbly 03c44d2ee8f24bd-0-ef35666bc8a69033 -o StaticGameConfig.mpa
		`),
	}
	gameConfigCmd.AddCommand(cmd)

	cmd.Flags().StringVarP(&o.flagOutput, "output", "o", "", "Path of the file to write the archive to (required)")
}

func (o *gameConfigDownloadOpts) Prepare(cmd *cobra.Command, args []string) error {
	if o.flagOutput == "" {
		return clierrors.NewUsageError("Missing required flag: --output (-o)").
			WithSuggestion("Give the path of the file to write the archive to, eg, '-o StaticGameConfig.mpa'")
	}
	return nil
}

func (o *gameConfigDownloadOpts) Run(cmd *cobra.Command) error {
	ctx := cmd.Context()

	if err := checkOutputPath(o.flagOutput, "StaticGameConfig.mpa"); err != nil {
		return err
	}

	client, _, err := resolveAdminAPIClient(ctx, o.argEnvironment)
	if err != nil {
		return err
	}

	id := o.argID
	if id == "" {
		id = adminapi.ActiveGameConfigOrLocalizationID
	}
	downloadedID, size, err := client.DownloadGameConfig(id, o.flagOutput)
	if err != nil {
		return err
	}

	if downloadedID == "" {
		downloadedID = "(unknown)"
	}
	log.Info().Msgf("%s Downloaded game config %s to %s (%d bytes)", styles.RenderSuccess("✅"), styles.RenderTechnical(downloadedID), styles.RenderTechnical(o.flagOutput), size)
	return nil
}
