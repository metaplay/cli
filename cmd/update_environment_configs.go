/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/hashicorp/go-version"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/filesetwriter"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/metaplay/cli/pkg/unityenvconfig"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// The first SDK release whose Unity editor matches environments by human ID, which is what this command writes.
var minSdkVersionEnvironmentConfigs = version.Must(version.NewVersion("34.0.0-0"))

// Command for writing the client configs of the project's environments into the Unity project's
// EnvironmentConfigs.json, from the Metaplay Portal.
type updateEnvironmentConfigsOpts struct {
	flagDryRun       bool
	flagUnityProject string
}

func init() {
	o := updateEnvironmentConfigsOpts{}

	cmd := &cobra.Command{
		Use:     "environment-configs [flags]",
		Aliases: []string{"env-configs"},
		Short:   "Write the project's environments into the Unity project's environment configs",
		Run:     runCommand(&o),
		Long: renderLong(&o, `
			Write the client configs of the project's environments into the Unity project's
			ProjectSettings/Metaplay/EnvironmentConfigs.json, from the Metaplay Portal.

			Requires Metaplay SDK Release 34 or later. The Unity project is found by looking for its
			ProjectSettings/Metaplay/EnvironmentConfigs.json under the project directory. If the project holds
			more than one Unity project, pick one with --unity-project.

			The file changes as it does when you paste an environment's config into the Unity editor's
			Environment Configs window:
			- An environment with no entry gets a new one, with the environment's human ID as its Id.
			- An existing entry gets its connection and admin API settings, and its display name, updated.
			  Its other settings, such as log levels and your game's own fields, are kept.
			- An entry in the format from before Release 34 that points to the environment's game server
			  takes the environment's human ID as its Id.
			- If both such an old-format entry and an entry with the human ID exist, neither is changed and the
			  environment is reported, so you can remove the one you do not need.

			Only the environments you can access are written. An environment whose config is not available is
			reported and its entry is left as it is. Entries for other environments, such as offline and
			localhost, are not changed, and no entry is ever removed.

			Close the Environment Configs window in the Unity editor before running this, or click its
			'Refresh Editor From File' button afterwards. Otherwise the window can save its own copy over the file.

			Related commands:
			- 'metaplay update project-environments' updates the environments in metaplay-project.yaml.
		`),
		Example: renderExample(`
			# Write the project's environments into the Unity project's environment configs.
			metaplay update environment-configs

			# Show what would change without writing anything.
			metaplay update environment-configs --dry-run

			# Write into a specific Unity project, relative to the project directory.
			metaplay update environment-configs --unity-project=MyGame
		`),
	}

	cmd.Flags().BoolVar(&o.flagDryRun, "dry-run", false, "Show what would change without writing the file")
	cmd.Flags().StringVar(&o.flagUnityProject, "unity-project", "", "Path to the Unity project within the project (default: auto-detect)")

	updateCmd.AddCommand(cmd)
}

func (o *updateEnvironmentConfigsOpts) Prepare(cmd *cobra.Command, args []string) error {
	return nil
}

func (o *updateEnvironmentConfigsOpts) Run(cmd *cobra.Command) error {
	project, err := resolveProject()
	if err != nil {
		return err
	}
	sdkMetadata, err := project.SdkMetadata()
	if err != nil {
		return err
	}
	if sdkMetadata.SdkVersion.LessThan(minSdkVersionEnvironmentConfigs) {
		return clierrors.Newf("Metaplay SDK Release 34 or later is required, this project uses %s", sdkMetadata.SdkVersion).
			WithSuggestion("Contact Metaplay support to configure your environments in Unity")
	}

	// Check the file before logging in, so a problem with it does not wait for a login.
	unityDir, err := o.resolveUnityProject(project)
	if err != nil {
		return err
	}
	path, original, err := readEnvironmentConfigs(unityDir)
	if err != nil {
		return err
	}

	authProvider, err := getAuthProvider(project, "metaplay")
	if err != nil {
		return err
	}
	tokenSet, err := tui.RequireLoggedIn(cmd.Context(), authProvider)
	if err != nil {
		return err
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle("Update Environment Configs from Portal"))
	log.Info().Msg("")

	response, err := portalapi.NewClient(tokenSet).ListProjectClientConfigs(project.Config.ProjectHumanID)
	if err != nil {
		return clierrors.Wrap(err, "Failed to fetch the environment configs from the Metaplay Portal")
	}
	return o.writeEnvironmentConfigs(cmd.Context(), path, original, response)
}

// resolveUnityProject returns the directory of the Unity project to write into: the one given with --unity-project,
// or else the one Unity project in the project directory that has environment configs. It refuses to guess between
// several, since writing into the wrong one would go unnoticed.
func (o *updateEnvironmentConfigsOpts) resolveUnityProject(project *metaproj.MetaplayProject) (string, error) {
	if o.flagUnityProject != "" {
		if err := validateUnityProjectPath(project.RelativeDir, o.flagUnityProject); err != nil {
			return "", clierrors.WrapUsageError(err, "Invalid --unity-project path")
		}
		return filepath.Join(project.RelativeDir, o.flagUnityProject), nil
	}

	unityProjects, err := findUnityProjectPaths(project.RelativeDir, 0, project.GetSdkRootDir())
	if err != nil {
		return "", clierrors.Wrapf(err, "Failed to look for the Unity project in %s", project.RelativeDir)
	}
	var found []string
	for _, relPath := range unityProjects {
		dir := filepath.Join(project.RelativeDir, relPath)
		for _, file := range []string{unityenvconfig.FilePath, unityenvconfig.LegacyFilePath} {
			if _, err := os.Stat(filepath.Join(dir, file)); err == nil {
				found = append(found, dir)
				break
			}
		}
	}
	switch len(found) {
	case 0:
		return "", clierrors.Newf("No Unity project with environment configs found in %s", project.RelativeDir).
			WithSuggestion("Open the Unity project in the Unity editor once, so the Metaplay SDK creates ProjectSettings/Metaplay/EnvironmentConfigs.json, or pick it with --unity-project=<path>")
	case 1:
		return found[0], nil
	default:
		return "", clierrors.Newf("Found more than one Unity project with environment configs: %s", strings.Join(found, ", ")).
			WithSuggestion("Pick one with --unity-project=<path>")
	}
}

// readEnvironmentConfigs reads and checks the Unity project's EnvironmentConfigs.json.
func readEnvironmentConfigs(unityDir string) (string, []byte, error) {
	legacyPath := filepath.Join(unityDir, unityenvconfig.LegacyFilePath)
	if _, err := os.Stat(legacyPath); err == nil {
		return "", nil, clierrors.Newf("Found environment configs in the old location %s", legacyPath).
			WithSuggestion("Open the project in the Unity editor once, so the Metaplay SDK moves them to ProjectSettings/Metaplay")
	}

	path := filepath.Join(unityDir, unityenvconfig.FilePath)
	contents, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, clierrors.Newf("No environment configs found at %s", path).
			WithSuggestion("Open the project in the Unity editor once, so the Metaplay SDK creates the file")
	} else if err != nil {
		return "", nil, clierrors.Wrapf(err, "Failed to read %s", path)
	}
	if _, _, err := unityenvconfig.Apply(contents, nil); err != nil {
		return "", nil, clierrors.Wrapf(err, "Failed to read %s", path).
			WithSuggestion("Check that the file is valid JSON, for example by opening the project in the Unity editor")
	}
	return path, contents, nil
}

// writeEnvironmentConfigs applies the Portal's configs to the file. An environment the Portal reports no
// complete config for is skipped, so its entry keeps whatever it held before.
func (o *updateEnvironmentConfigsOpts) writeEnvironmentConfigs(ctx context.Context, path string, original []byte, response *portalapi.ListProjectClientConfigsResponse) error {
	environments, unavailable := environmentsFromPortal(response)
	for _, skip := range unavailable {
		log.Warn().Msgf("  %s %s: not updated, %s", styles.RenderWarning("!"), styles.RenderTechnical(skip.humanID), skip.reason)
	}
	if len(response.Environments) == 0 {
		log.Info().Msg(styles.RenderMuted("You can access no environments in this project."))
	}

	updated, changes, err := unityenvconfig.Apply(original, environments)
	if err != nil {
		return clierrors.Wrapf(err, "Failed to update %s", path)
	}
	skipped := len(unavailable)
	migrated := false
	for _, change := range changes {
		logEnvironmentConfigChange(change)
		if change.Outcome == unityenvconfig.Conflict {
			skipped++
		}
		migrated = migrated || change.Outcome == unityenvconfig.Migrated
	}

	log.Info().Msg("")
	switch {
	case bytes.Equal(updated, original):
		log.Info().Msgf("%s is up to date.", styles.RenderTechnical(path))
	case o.flagDryRun:
		log.Info().Msgf("Dry run: %s was not written.", styles.RenderTechnical(path))
	default:
		plan := filesetwriter.NewPlan(tui.IsInteractiveMode()).AddUpdate(path, updated, 0o644, "update environment configs")
		if err := plan.Scan(); err != nil {
			return err
		}
		if err := plan.WaitForWritable(ctx, false); err != nil {
			return err
		}
		if err := plan.Execute(); err != nil {
			return err
		}
		log.Info().Msg(styles.RenderMuted("If the Environment Configs window is open in the Unity editor, click 'Refresh Editor From File'."))
	}
	if migrated {
		log.Info().Msg(styles.RenderMuted("A renamed environment that was your active one must be selected again in the Unity editor."))
	}
	if skipped > 0 {
		log.Warn().Msgf("%d environment(s) were not updated, see above.", skipped)
	}
	return nil
}

func logEnvironmentConfigChange(change unityenvconfig.Change) {
	id := styles.RenderTechnical(change.HumanID)
	switch change.Outcome {
	case unityenvconfig.Added:
		log.Info().Msgf("  %s %s: added", styles.RenderSuccess("+"), id)
	case unityenvconfig.Updated:
		log.Info().Msgf("  %s %s: updated", styles.RenderSuccess("*"), id)
	case unityenvconfig.Migrated:
		log.Info().Msgf("  %s %s: updated, and renamed from %s", styles.RenderSuccess("*"), id, styles.RenderTechnical(change.PreviousID))
	case unityenvconfig.Unchanged:
		log.Info().Msgf("  %s %s: up to date", styles.RenderMuted("="), id)
	case unityenvconfig.Conflict:
		log.Warn().Msgf("  %s %s: not updated, because both %s and %s point to its game server. Remove the one you do not need in the Unity editor, and run this again",
			styles.RenderWarning("!"), id, styles.RenderTechnical(change.PreviousID), id)
	}
}

// unavailableEnvironment is an environment the Portal reports no complete config for.
type unavailableEnvironment struct {
	humanID string
	reason  string
}

// environmentsFromPortal converts the Portal's environments, setting aside each one that has no complete config.
// An environment set aside is never written, so its entry keeps whatever it held before.
func environmentsFromPortal(response *portalapi.ListProjectClientConfigsResponse) ([]unityenvconfig.Environment, []unavailableEnvironment) {
	var environments []unityenvconfig.Environment
	var unavailable []unavailableEnvironment
	for _, env := range response.Environments {
		config := env.ClientConfig
		if config == nil {
			unavailable = append(unavailable, unavailableEnvironment{env.EnvironmentId, derefString(env.UnavailableReason)})
			continue
		}
		oauth2 := config.Oauth2
		converted := unityenvconfig.Environment{
			HumanID:         env.EnvironmentId,
			DisplayName:     env.Name,
			ServerHost:      config.ServerHost,
			ServerPorts:     config.ServerPorts,
			WebSocketPorts:  config.WebSocketPorts,
			TLS:             config.Tls,
			CdnBaseURL:      config.CdnBaseUrl,
			PublicWebAPIURL: config.PublicWebApiUrl,
			AdminAPIBaseURL: config.AdminApiBaseUrl,
			OAuth2: unityenvconfig.OAuth2{
				ClientID:              oauth2.ClientId,
				ClientSecret:          derefString(oauth2.ClientSecret),
				Audience:              derefString(oauth2.Audience),
				AuthorizationEndpoint: oauth2.AuthorizationEndpoint,
				TokenEndpoint:         oauth2.TokenEndpoint,
				LocalCallback:         derefString(oauth2.LocalCallback),
				UseStateParameter:     oauth2.UseStateParameter,
			},
		}
		if err := converted.Validate(); err != nil {
			unavailable = append(unavailable, unavailableEnvironment{env.EnvironmentId, "the Portal's config for it is incomplete: " + err.Error()})
			continue
		}
		environments = append(environments, converted)
	}
	return environments, unavailable
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
