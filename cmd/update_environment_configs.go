/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/metaplay/cli/pkg/unityenvconfig"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// The first SDK release whose Unity editor matches environments by human ID, which is what this command writes.
const minSdkMajorVersionEnvironmentConfigs = 34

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
	if filepath.IsAbs(o.flagUnityProject) || strings.Contains(o.flagUnityProject, "..") {
		return clierrors.NewUsageErrorf("Invalid --unity-project path %q", o.flagUnityProject).
			WithSuggestion("Give the Unity project's path relative to the project directory")
	}
	return nil
}

func (o *updateEnvironmentConfigsOpts) Run(cmd *cobra.Command) error {
	project, err := resolveProject()
	if err != nil {
		return err
	}
	configPath, err := environmentConfigsPath(project, o.flagUnityProject)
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
	return o.writeEnvironmentConfigs(configPath, response)
}

// environmentConfigsPath checks that the project can take environment configs from this command, and returns
// the path of its EnvironmentConfigs.json.
func environmentConfigsPath(project *metaproj.MetaplayProject, unityProject string) (string, error) {
	sdkMetadata, err := project.SdkMetadata()
	if err != nil {
		return "", err
	}
	if sdkMetadata.SdkVersion.Segments()[0] < minSdkMajorVersionEnvironmentConfigs {
		return "", clierrors.Newf("Metaplay SDK Release %d or later is required, this project uses %s", minSdkMajorVersionEnvironmentConfigs, sdkMetadata.SdkVersion).
			WithSuggestion("Contact Metaplay support to configure your environments in Unity")
	}

	unityDir := filepath.Join(project.RelativeDir, unityProject)
	if unityProject == "" {
		unityDir, err = findEnvironmentConfigsProject(project.RelativeDir, project.GetSdkRootDir())
		if err != nil {
			return "", err
		}
	}

	legacyPath := filepath.Join(unityDir, unityenvconfig.LegacyFilePath)
	if _, err := os.Stat(legacyPath); err == nil {
		return "", clierrors.Newf("Found environment configs in the old location %s", legacyPath).
			WithSuggestion("Open the project in the Unity editor once, so the Metaplay SDK moves them to ProjectSettings/Metaplay")
	}

	path := filepath.Join(unityDir, unityenvconfig.FilePath)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", clierrors.Newf("No environment configs found at %s", path).
				WithSuggestion("Open the project in the Unity editor once, so the Metaplay SDK creates the file")
		}
		return "", clierrors.Wrapf(err, "Failed to read %s", path)
	}
	return path, nil
}

// findEnvironmentConfigsProject finds the one Unity project under the project directory that holds environment
// configs, skipping the Metaplay SDK's own samples. It refuses to guess between several, since writing into the
// wrong one would go unnoticed.
func findEnvironmentConfigsProject(projectDir, sdkDir string) (string, error) {
	var found []string
	err := filepath.WalkDir(projectDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		if path != projectDir && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "Library" || entry.Name() == "node_modules" || filepath.Clean(path) == filepath.Clean(sdkDir)) {
			return filepath.SkipDir
		}
		for _, file := range []string{unityenvconfig.FilePath, unityenvconfig.LegacyFilePath} {
			if _, err := os.Stat(filepath.Join(path, file)); err == nil {
				found = append(found, path)
				return filepath.SkipDir
			}
		}
		return nil
	})
	if err != nil {
		return "", clierrors.Wrapf(err, "Failed to look for the Unity project in %s", projectDir)
	}
	switch len(found) {
	case 0:
		return "", clierrors.Newf("No Unity project with environment configs found in %s", projectDir).
			WithSuggestion("Open the Unity project in the Unity editor once, so the Metaplay SDK creates ProjectSettings/Metaplay/EnvironmentConfigs.json, or pick it with --unity-project=<path>")
	case 1:
		return found[0], nil
	default:
		return "", clierrors.Newf("Found more than one Unity project with environment configs: %s", strings.Join(found, ", ")).
			WithSuggestion("Pick one with --unity-project=<path>")
	}
}

// writeEnvironmentConfigs applies the Portal's configs to the file. An environment the Portal reports no
// complete config for is skipped, so its entry keeps whatever it held before.
func (o *updateEnvironmentConfigsOpts) writeEnvironmentConfigs(path string, response *portalapi.ListProjectClientConfigsResponse) error {
	environments, unavailable := environmentsFromPortal(response)
	skipped := len(unavailable)
	for _, skip := range unavailable {
		log.Warn().Msgf("  %s %s: not updated, %s", styles.RenderWarning("!"), styles.RenderTechnical(skip.humanID), skip.reason)
	}

	original, err := os.ReadFile(path)
	if err != nil {
		return clierrors.Wrapf(err, "Failed to read %s", path)
	}
	updated, changes, err := unityenvconfig.Apply(original, environments)
	if err != nil {
		return clierrors.Wrapf(err, "Failed to update %s", path).
			WithSuggestion("Check that the file is valid JSON, for example by opening the project in the Unity editor")
	}

	migrated := 0
	for _, change := range changes {
		id := styles.RenderTechnical(change.HumanID)
		switch change.Outcome {
		case unityenvconfig.Added:
			log.Info().Msgf("  %s %s: added", styles.RenderSuccess("+"), id)
		case unityenvconfig.Updated:
			log.Info().Msgf("  %s %s: updated", styles.RenderSuccess("*"), id)
		case unityenvconfig.Migrated:
			log.Info().Msgf("  %s %s: updated, and renamed from %s", styles.RenderSuccess("*"), id, styles.RenderTechnical(change.PreviousID))
			migrated++
		case unityenvconfig.Unchanged:
			log.Info().Msgf("  %s %s: up to date", styles.RenderMuted("="), id)
		case unityenvconfig.Conflict:
			log.Warn().Msgf("  %s %s: not updated, because both %s and %s point to its game server. Remove the one you do not need in the Unity editor, and run this again",
				styles.RenderWarning("!"), id, styles.RenderTechnical(change.PreviousID), id)
			skipped++
		}
	}
	if len(response.Environments) == 0 {
		log.Info().Msg(styles.RenderMuted("You can access no environments in this project."))
	}

	log.Info().Msg("")
	if string(updated) == string(original) {
		log.Info().Msgf("%s is up to date.", styles.RenderTechnical(path))
	} else if o.flagDryRun {
		log.Info().Msgf("Dry run: %s was not written.", styles.RenderTechnical(path))
	} else {
		if err := writeFileReplacing(path, updated); err != nil {
			return clierrors.Wrapf(err, "Failed to write %s", path)
		}
		log.Info().Msg(styles.RenderSuccess(fmt.Sprintf("✅ Updated %s", path)))
		log.Info().Msg(styles.RenderMuted("If the Environment Configs window is open in the Unity editor, click 'Refresh Editor From File'."))
	}
	if migrated > 0 {
		log.Info().Msg(styles.RenderMuted("A renamed environment that was your active one must be selected again in the Unity editor."))
	}
	if skipped > 0 {
		log.Warn().Msgf("%d environment(s) were not updated, see above.", skipped)
	}
	return nil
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

// writeFileReplacing writes the file through a temporary file in the same directory, so a failed write never
// leaves it half written. The file keeps its permissions.
func writeFileReplacing(path string, data []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".EnvironmentConfigs-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(temp.Name(), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}
