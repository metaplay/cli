/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"os"
	"path/filepath"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/adminapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Upload a localization archive to an environment, and optionally publish it.
type localizationUploadOpts struct {
	UsePositionalArgs

	argEnvironment  string
	argFile         string
	flagName        string
	flagDescription string
	flagPublish     bool
	flagFormat      string
}

func init() {
	o := localizationUploadOpts{}

	args := o.Arguments()
	args.AddStringArgument(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")
	args.AddStringArgument(&o.argFile, "FILE", "Path of the localization archive to upload.")

	cmd := &cobra.Command{
		Use:   "upload ENVIRONMENT FILE [flags]",
		Short: "[preview] Upload a localization archive",
		Run:   runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is in preview and subject to change!

			Upload a localization archive to the target environment.

			With --publish, also publish the uploaded localization, making it the active
			localization. If the publish fails, the uploaded localization is removed.

			{Arguments}
		`),
		Example: renderExample(`
			# Upload a localization archive to environment 'nimbly'.
			metaplay localization upload nimbly Localizations.mpa

			# Upload with a name and a description.
			metaplay localization upload nimbly Localizations.mpa --name "Summer event" --description "New translations"

			# Upload and publish.
			metaplay localization upload nimbly Localizations.mpa --publish

			# Upload and print the result in JSON format.
			metaplay localization upload nimbly Localizations.mpa --format=json
		`),
	}
	localizationCmd.AddCommand(cmd)

	flags := cmd.Flags()
	flags.StringVar(&o.flagName, "name", "", "Name of the localization")
	flags.StringVar(&o.flagDescription, "description", "", "Description of the localization")
	flags.BoolVar(&o.flagPublish, "publish", false, "Publish the uploaded localization, making it the active one")
	flags.StringVar(&o.flagFormat, "format", "text", "Output format: 'text' or 'json'")
}

func (o *localizationUploadOpts) Prepare(cmd *cobra.Command, args []string) error {
	return validateFormat(o.flagFormat)
}

func (o *localizationUploadOpts) Run(cmd *cobra.Command) error {
	redirectLogForJSON(o.flagFormat)

	ctx := cmd.Context()

	archivePath, err := filepath.Abs(o.argFile)
	if err != nil {
		return clierrors.Wrapf(err, "Failed to resolve path '%s'", o.argFile)
	}
	archive, err := os.ReadFile(archivePath)
	if err != nil {
		return clierrors.Wrapf(err, "Failed to read localization archive '%s'", archivePath)
	}

	client, envConfig, err := resolveAdminAPIClient(ctx, o.argEnvironment)
	if err != nil {
		return err
	}

	title := "Upload Localization"
	if o.flagPublish {
		title = "Upload and Publish Localization"
	}
	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle(title))
	log.Info().Msg("")
	log.Info().Msgf("Archive:      %s", styles.RenderTechnical(archivePath))
	log.Info().Msgf("Environment:  %s", styles.RenderTechnical(envConfig.Name))
	log.Info().Msg("")

	id, err := client.UploadLocalization(ctx, archive, adminapi.LocalizationUploadParams{
		Name:        o.flagName,
		Description: o.flagDescription,
		Publish:     o.flagPublish,
	})
	if err != nil {
		return err
	}

	if o.flagPublish {
		log.Info().Msgf("%s Uploaded and published localization %s", styles.RenderSuccess("✅"), styles.RenderTechnical(id))
	} else {
		log.Info().Msgf("%s Uploaded localization %s", styles.RenderSuccess("✅"), styles.RenderTechnical(id))
	}

	if o.flagFormat == formatJSON {
		return printJSON(map[string]string{"id": id})
	}
	return nil
}
