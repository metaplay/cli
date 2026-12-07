/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"os"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/adminapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Download a game config archive from an environment.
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
	args.AddStringArgumentOpt(&o.argID, "ID", "Id of the game config to download, or 'active' for the active one (default: 'active').")

	cmd := &cobra.Command{
		Use:   "download ENVIRONMENT [ID|active] -o FILE [flags]",
		Short: "[preview] Download a game config archive from an environment",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Download the static archive of a game config in the target environment, and print
			the id of the downloaded game config. Without ID, downloads the active game config.

			{Arguments}

			Related commands:
			- 'metaplay gameconfig list ENVIRONMENT' lists the game configs and their ids.
			- 'metaplay gameconfig print FILE' prints the contents of the downloaded archive.
		`),
		Example: renderExample(`
			# Download the active game config of environment 'nimbly'.
			metaplay gameconfig download nimbly -o StaticGameConfig.mpa

			# Download a specific game config, by the id that list printed.
			metaplay gameconfig download nimbly CONFIG_ID -o StaticGameConfig.mpa
		`),
	}

	gameConfigCmd.AddCommand(cmd)

	flags := cmd.Flags()
	flags.StringVarP(&o.flagOutput, "output", "o", "", "Path of the file to write the archive to (required)")
}

func (o *gameConfigDownloadOpts) Prepare(cmd *cobra.Command, args []string) error {
	if o.flagOutput == "" {
		return clierrors.NewUsageError("Missing required flag: --output (-o)").
			WithSuggestion("Give the path of the file to write the archive to, eg, '-o StaticGameConfig.mpa'")
	}
	return nil
}

// gameConfigDownloadID returns the admin API id for the ID argument: the active game config
// for "" or "active", otherwise the argument as is.
func gameConfigDownloadID(argID string) string {
	if argID == "" || argID == "active" {
		return adminapi.ActiveGameConfigID
	}
	return argID
}

func (o *gameConfigDownloadOpts) Run(cmd *cobra.Command) error {
	ctx := cmd.Context()

	project, err := tryResolveProject()
	if err != nil {
		return err
	}

	client, _, err := resolveAdminAPIClient(ctx, project, o.argEnvironment)
	if err != nil {
		return err
	}

	archive, downloadedID, err := client.DownloadGameConfig(ctx, gameConfigDownloadID(o.argID))
	if err != nil {
		return err
	}

	if err := os.WriteFile(o.flagOutput, archive, 0o644); err != nil {
		return clierrors.Wrapf(err, "Failed to write the game config archive to '%s'", o.flagOutput)
	}

	if downloadedID == "" {
		downloadedID = "(unknown)"
	}
	log.Info().Msgf("%s Downloaded game config %s to %s (%d bytes)", styles.RenderSuccess("✅"), styles.RenderTechnical(downloadedID), styles.RenderTechnical(o.flagOutput), len(archive))
	return nil
}
