/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/environmentconfigs"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
)

// planEnvironmentConfigs computes the game client's EnvironmentConfigs.json files with the client configs of the
// project's environments from the Metaplay Portal. It writes nothing. A project with no such file, such as one
// with only a web client, or with an SDK older than the file format this knows, gets no plan and one line saying why.
func planEnvironmentConfigs(project *metaproj.MetaplayProject, portalClient *portalapi.Client) ([]plannedFile, error) {
	log.Info().Msg("")
	clientProjects, err := findClientProjectsWithEnvironmentConfigs(project)
	if err != nil {
		return nil, err
	}
	if len(clientProjects) == 0 {
		log.Info().Msg(styles.RenderMuted("No game client with an EnvironmentConfigs.json found, so there are no environment configs to update."))
		return nil, nil
	}
	// The SDK release decides the file's format. Without a supported one the files are left alone, before
	// anything in them is read.
	sdkMetadata, err := project.SdkMetadata()
	if err != nil {
		log.Warn().Msgf("EnvironmentConfigs.json was not updated: the project's Metaplay SDK version could not be read (%v).", err)
		return nil, nil
	}
	format, ok := environmentconfigs.FormatForSDK(sdkMetadata.SdkVersion.Segments()[0])
	if !ok {
		log.Warn().Msgf("EnvironmentConfigs.json was not updated: it needs Metaplay SDK Release %d or later, and this project uses %s.",
			environmentconfigs.MinSDKRelease, sdkMetadata.SdkVersion)
		return nil, nil
	}
	var files []environmentConfigsFile
	for _, dir := range clientProjects {
		file, err := readUnityEnvironmentConfigs(dir)
		if err != nil {
			return nil, err
		}
		if file != nil {
			files = append(files, *file)
		}
	}

	response, err := portalClient.ListProjectClientConfigs(project.Config.ProjectHumanID)
	if err != nil {
		return nil, clierrors.Wrap(err, "Failed to fetch the environment configs from the Metaplay Portal")
	}
	return planEnvironmentConfigFiles(files, response, format)
}

// planEnvironmentConfigFiles applies the Portal's configs to each file's contents and says what changes in each.
// An environment the Portal reports no complete config for is reported under each file and applied to none, so its
// entries keep whatever they held before.
func planEnvironmentConfigFiles(files []environmentConfigsFile, response *portalapi.ListProjectClientConfigsResponse, format environmentconfigs.Format) ([]plannedFile, error) {
	environments, unavailable := environmentsFromPortal(response)
	var planned []plannedFile
	for _, file := range files {
		log.Info().Msgf("%s:", styles.RenderTechnical(file.path))
		for _, skip := range unavailable {
			log.Warn().Msgf("  %s %s: not updated, %s", styles.RenderWarning("!"), styles.RenderTechnical(skip.humanID), skip.reason)
		}
		updated, changes, err := environmentconfigs.Apply(file.contents, environments, format)
		if err != nil {
			return nil, clierrors.Wrapf(err, "Failed to update %s", file.path)
		}
		migrated := false
		for _, change := range changes {
			logEnvironmentConfigChange(change)
			migrated = migrated || change.Outcome == environmentconfigs.Migrated
		}
		if len(response.Environments) == 0 {
			log.Info().Msg(styles.RenderMuted("  No visible environments. File left unchanged."))
		}
		if migrated {
			log.Info().Msg(styles.RenderMuted("  A renamed environment that was your active one must be selected again in the Unity editor."))
		}
		planned = append(planned, plannedFile{path: file.path, content: updated,
			afterWrite: "If the Environment Configs window is open in the Unity editor, click 'Refresh Editor From File'."})
	}
	return planned, nil
}

// environmentConfigsFile is one client project's EnvironmentConfigs.json.
type environmentConfigsFile struct {
	path     string
	contents []byte
}

// findClientProjectsWithEnvironmentConfigs finds the game's client projects that have environment configs, from
// the project directory: the one that holds metaplay-project.yaml. Where a client project keeps the file depends
// on its game engine, and Unity is the one engine with environment configs so far. Projects in the SDK directory,
// and in a directory with a metaplay-project.yaml of its own, are not this game's, so they are skipped.
func findClientProjectsWithEnvironmentConfigs(project *metaproj.MetaplayProject) ([]string, error) {
	unityProjects, err := findUnityProjectPaths(project.RelativeDir, 0, project.GetSdkRootDir())
	if err != nil {
		return nil, clierrors.Wrapf(err, "Failed to look for the game's client projects in %s", project.RelativeDir)
	}
	var found []string
	for _, relPath := range unityProjects {
		if inNestedMetaplayProject(project.RelativeDir, relPath) {
			continue
		}
		dir := filepath.Join(project.RelativeDir, relPath)
		for _, file := range []string{environmentconfigs.UnityFilePath, environmentconfigs.UnityLegacyFilePath} {
			if _, err := os.Stat(filepath.Join(dir, file)); err == nil {
				found = append(found, dir)
				break
			}
		}
	}
	return found, nil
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
	case environmentconfigs.SharedName:
		log.Warn().Msgf("  %s %s: not updated, because another environment has the same name, and this SDK release finds an entry by the name",
			styles.RenderWarning("!"), id)
	case environmentconfigs.Conflict:
		if change.PreviousID == change.ConflictingID {
			log.Warn().Msgf("  %s %s: not updated, because more than one entry has the Id %s. Remove the one you do not need in the Unity editor, and run this command again",
				styles.RenderWarning("!"), id, styles.RenderTechnical(change.PreviousID))
			return
		}
		log.Warn().Msgf("  %s %s: not updated, because both %s and %s point to its game server. Remove the one you do not need in the Unity editor, and run this command again",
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
	// The file identifies an entry by the environment's ID alone, so an ID on two stacks cannot be written.
	stacks := make(map[string]int)
	for _, env := range response.Environments {
		stacks[env.EnvironmentId]++
	}
	for _, env := range response.Environments {
		if stacks[env.EnvironmentId] > 1 {
			unavailable = append(unavailable, unavailableEnvironment{env.EnvironmentId,
				"this environment ID exists on more than one stack, here on " + env.StackDomain})
			continue
		}
		config := env.ClientConfig
		if config == nil {
			unavailable = append(unavailable, unavailableEnvironment{env.EnvironmentId, env.Unavailable.Reason})
			continue
		}
		connection, oauth2 := config.Connection, config.AdminApi.Oauth2
		converted := environmentconfigs.Environment{
			HumanID:         env.EnvironmentId,
			DisplayName:     env.Name,
			Type:            env.EnvironmentType,
			ServerHost:      connection.ServerHost,
			ServerPorts:     connection.ServerPorts,
			WebSocketPorts:  connection.WebSocketPorts,
			TLS:             connection.Tls,
			CdnBaseURL:      connection.CdnBaseUrl,
			PublicWebAPIURL: connection.PublicWebApiUrl,
			AdminAPIBaseURL: config.AdminApi.BaseUrl,
			OAuth2: environmentconfigs.OAuth2{
				ClientID:              oauth2.ClientId,
				ClientSecret:          oauth2.ClientSecret,
				Audience:              oauth2.Audience,
				AuthorizationEndpoint: oauth2.AuthorizationEndpoint,
				TokenEndpoint:         oauth2.TokenEndpoint,
				LocalCallback:         oauth2.LocalCallback,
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
