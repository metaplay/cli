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

	"github.com/hashicorp/go-version"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/environmentconfigs"
	"github.com/metaplay/cli/pkg/filesetwriter"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// The first SDK release that matches environments by human ID, which is what this command writes.
var minSdkVersionEnvironmentConfigs = version.Must(version.NewVersion("34.0.0-0"))

// Command for writing the client configs of the project's environments into the game client's
// EnvironmentConfigs.json, from the Metaplay Portal.
type updateEnvironmentConfigsOpts struct {
	flagDryRun bool
}

func init() {
	o := updateEnvironmentConfigsOpts{}

	cmd := &cobra.Command{
		Use:     "environment-configs [flags]",
		Aliases: []string{"env-configs"},
		Short:   "Write the project's environments into the game client's environment configs",
		Run:     runCommand(&o),
		Long: renderLong(&o, `
			Write the client configs of the project's environments into the game client's
			EnvironmentConfigs.json, from the Metaplay Portal.

			Requires Metaplay SDK Release 34 or later. The file is found from the project directory, the one
			that holds metaplay-project.yaml. In a Unity project it is
			ProjectSettings/Metaplay/EnvironmentConfigs.json. If the project holds more than one client project
			with environment configs, each one is updated.

			The file is the game client's list of the cloud environments it can connect to. It changes like this:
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

			In Unity, close the Environment Configs window before running this, or click its 'Refresh Editor
			From File' button afterwards. Otherwise the window can save its own copy over the file.

			Related commands:
			- 'metaplay update project-environments' updates the environments in metaplay-project.yaml.
		`),
		Example: renderExample(`
			# Write the project's environments into the game client's environment configs.
			metaplay update environment-configs

			# Show what would change without writing anything.
			metaplay update environment-configs --dry-run
		`),
	}

	cmd.Flags().BoolVar(&o.flagDryRun, "dry-run", false, "Show what would change without writing the file")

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
			WithSuggestion("Contact Metaplay support to configure your environments in the game client")
	}

	// Check the files before logging in, so a problem with one does not wait for a login.
	if _, err := readEnvironmentConfigFiles(project); err != nil {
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

	// Read the files again, so an edit saved during the login is not written over.
	files, err := readEnvironmentConfigFiles(project)
	if err != nil {
		return err
	}
	return o.updateFiles(cmd.Context(), files, response)
}

// updateFiles applies the Portal's configs to each file. An environment the Portal reports no complete config
// for is reported once and written to no file, so its entries keep whatever they held before.
func (o *updateEnvironmentConfigsOpts) updateFiles(ctx context.Context, files []environmentConfigsFile, response *portalapi.ListProjectClientConfigsResponse) error {
	environments, unavailable := environmentsFromPortal(response)
	if len(response.Environments) == 0 {
		log.Info().Msg(styles.RenderMuted("You can access no environments in this project."))
	}
	for _, skip := range unavailable {
		log.Warn().Msgf("  %s %s: not updated, %s", styles.RenderWarning("!"), styles.RenderTechnical(skip.humanID), skip.reason)
	}
	if len(unavailable) > 0 {
		log.Info().Msg("")
	}

	for _, file := range files {
		if len(files) > 1 {
			log.Info().Msgf("%s:", styles.RenderTechnical(file.path))
		}
		if err := o.updateFile(ctx, file, environments); err != nil {
			return err
		}
		if len(files) > 1 {
			log.Info().Msg("")
		}
	}
	if len(unavailable) > 0 {
		log.Warn().Msgf("%d environment(s) have no config available and were not updated, see above.", len(unavailable))
	}
	return nil
}

// environmentConfigsFile is one client project's EnvironmentConfigs.json.
type environmentConfigsFile struct {
	path     string
	contents []byte
}

// readEnvironmentConfigFiles reads the environment configs of each of the game's client projects, found from the
// project directory: the one that holds metaplay-project.yaml. Where a client project keeps the file depends on
// its game engine, and Unity is the one engine with environment configs so far. Projects in the SDK directory, and
// in a directory with a metaplay-project.yaml of its own, are not this game's, so they are skipped.
func readEnvironmentConfigFiles(project *metaproj.MetaplayProject) ([]environmentConfigsFile, error) {
	unityProjects, err := findUnityProjectPaths(project.RelativeDir, 0, project.GetSdkRootDir())
	if err != nil {
		return nil, clierrors.Wrapf(err, "Failed to look for the game's client projects in %s", project.RelativeDir)
	}
	var files []environmentConfigsFile
	for _, relPath := range unityProjects {
		if inNestedMetaplayProject(project.RelativeDir, relPath) {
			continue
		}
		file, err := readUnityEnvironmentConfigs(filepath.Join(project.RelativeDir, relPath))
		if err != nil {
			return nil, err
		}
		if file != nil {
			files = append(files, *file)
		}
	}
	if len(files) == 0 {
		return nil, clierrors.Newf("No environment configs found in %s", project.RelativeDir).
			WithSuggestion("Open the game's Unity project in the Unity editor once, so the Metaplay SDK creates ProjectSettings/Metaplay/EnvironmentConfigs.json")
	}
	return files, nil
}

// inNestedMetaplayProject reports whether a directory below the project directory belongs to another Metaplay
// project: one with a metaplay-project.yaml of its own, such as an SDK sample copied beside the game.
func inNestedMetaplayProject(projectDir string, relPath string) bool {
	for dir := relPath; dir != "." && dir != string(filepath.Separator); dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(projectDir, dir, metaproj.ConfigFileName)); err == nil {
			return true
		}
	}
	return false
}

// readUnityEnvironmentConfigs reads and checks a Unity project's EnvironmentConfigs.json. It returns nil for a
// Unity project that has none, such as a tool that is not a game client.
func readUnityEnvironmentConfigs(unityDir string) (*environmentConfigsFile, error) {
	legacyPath := filepath.Join(unityDir, environmentconfigs.UnityLegacyFilePath)
	if _, err := os.Stat(legacyPath); err == nil {
		return nil, clierrors.Newf("Found environment configs in the old location %s", legacyPath).
			WithSuggestion("Open the project in the Unity editor once, so the Metaplay SDK moves them to ProjectSettings/Metaplay")
	}

	path := filepath.Join(unityDir, environmentconfigs.UnityFilePath)
	contents, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, clierrors.Wrapf(err, "Failed to read %s", path)
	}
	if err := environmentconfigs.Check(contents); err != nil {
		return nil, clierrors.Wrapf(err, "Failed to read %s", path).
			WithSuggestion("Check that the file is valid JSON, for example by opening the project in the Unity editor")
	}
	return &environmentConfigsFile{path, contents}, nil
}

// updateFile applies the environments to one file and writes it if it changed.
func (o *updateEnvironmentConfigsOpts) updateFile(ctx context.Context, file environmentConfigsFile, environments []environmentconfigs.Environment) error {
	updated, changes, err := environmentconfigs.Apply(file.contents, environments)
	if err != nil {
		return clierrors.Wrapf(err, "Failed to update %s", file.path)
	}
	conflicts := 0
	migrated := false
	for _, change := range changes {
		logEnvironmentConfigChange(change)
		if change.Outcome == environmentconfigs.Conflict {
			conflicts++
		}
		migrated = migrated || change.Outcome == environmentconfigs.Migrated
	}

	log.Info().Msg("")
	path := styles.RenderTechnical(file.path)
	switch {
	case bytes.Equal(updated, file.contents) && conflicts > 0:
		log.Info().Msgf("%s was not changed.", path)
	case bytes.Equal(updated, file.contents):
		log.Info().Msgf("%s is up to date.", path)
	case o.flagDryRun:
		log.Info().Msgf("Dry run: %s was not written.", path)
	default:
		plan := filesetwriter.NewPlan(tui.IsInteractiveMode()).AddUpdate(file.path, updated, 0o644, "update environment configs")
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
	if conflicts > 0 {
		log.Warn().Msgf("%d environment(s) were not updated in this file, see above.", conflicts)
	}
	return nil
}

func logEnvironmentConfigChange(change environmentconfigs.Change) {
	id := styles.RenderTechnical(change.HumanID)
	switch change.Outcome {
	case environmentconfigs.Added:
		log.Info().Msgf("  %s %s: added", styles.RenderSuccess("+"), id)
	case environmentconfigs.Updated:
		log.Info().Msgf("  %s %s: updated", styles.RenderSuccess("*"), id)
	case environmentconfigs.Migrated:
		log.Info().Msgf("  %s %s: updated, and renamed from %s", styles.RenderSuccess("*"), id, styles.RenderTechnical(change.PreviousID))
	case environmentconfigs.Unchanged:
		log.Info().Msgf("  %s %s: up to date", styles.RenderMuted("="), id)
	case environmentconfigs.Conflict:
		log.Warn().Msgf("  %s %s: not updated, because both %s and %s point to its game server. Remove the one you do not need in the Unity editor, and run this again",
			styles.RenderWarning("!"), id, styles.RenderTechnical(change.PreviousID), styles.RenderTechnical(change.ConflictingID))
	default:
		log.Panic().Msgf("Unknown environment config outcome %d", change.Outcome)
	}
}

// unavailableEnvironment is an environment the Portal reports no complete config for.
type unavailableEnvironment struct {
	humanID string
	reason  string
}

// environmentsFromPortal converts the Portal's environments, setting aside each one that has no complete config.
// An environment set aside is never written, so its entry keeps whatever it held before.
func environmentsFromPortal(response *portalapi.ListProjectClientConfigsResponse) ([]environmentconfigs.Environment, []unavailableEnvironment) {
	var environments []environmentconfigs.Environment
	var unavailable []unavailableEnvironment
	for _, env := range response.Environments {
		config := env.ClientConfig
		if config == nil {
			unavailable = append(unavailable, unavailableEnvironment{env.EnvironmentId, derefString(env.UnavailableReason)})
			continue
		}
		oauth2 := config.Oauth2
		var additionalServerHosts []string
		if config.AdditionalZones != nil {
			for _, zone := range *config.AdditionalZones {
				additionalServerHosts = append(additionalServerHosts, zone.ServerHost)
			}
		}
		converted := environmentconfigs.Environment{
			HumanID:               env.EnvironmentId,
			DisplayName:           env.Name,
			ServerHost:            config.ServerHost,
			AdditionalServerHosts: additionalServerHosts,
			ServerPorts:           config.ServerPorts,
			WebSocketPorts:        config.WebSocketPorts,
			TLS:                   config.Tls,
			CdnBaseURL:            config.CdnBaseUrl,
			PublicWebAPIURL:       config.PublicWebApiUrl,
			AdminAPIBaseURL:       config.AdminApiBaseUrl,
			OAuth2: environmentconfigs.OAuth2{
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
