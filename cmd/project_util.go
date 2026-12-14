/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
)

// errProjectNotFound marks the case where no metaplay-project.yaml was found
// from the current directory upwards. Useful for detecting when a command was
// not run in a project directory.
var errProjectNotFound = errors.New("metaplay-project.yaml not found")

// Locate the Metaplay project directory, i.e., where metaplay-project.yaml is located.
// If flagProjectConfigPath is given, use it as the directory or project file path.
// Otherwise, try to locate the config file from the current directory.
// The (relative or absolute) path to the project directory is returned.
// If no project is found from the current directory, the error wraps errProjectNotFound.
// \todo Does not handle case mismatches well, eg: -p ..\samples\idler breaks in docker build on Windows
func findProjectDirectory() (string, error) {
	// If the flag is provided, check if it's a valid directory or file path
	if flagProjectConfigPath != "" {
		log.Debug().Msgf("Try to locate Metaplay project in path '%s'", flagProjectConfigPath)
		info, err := os.Stat(flagProjectConfigPath)
		if err != nil {
			return "", clierrors.Newf("Path '%s' does not exist", flagProjectConfigPath).
				WithCause(err).
				WithSuggestion("Check that the path is correct")
		}

		if info.IsDir() {
			// Check if the config file exists in the specified directory
			configFilePath := filepath.Join(flagProjectConfigPath, metaproj.ConfigFileName)
			if _, err := os.Stat(configFilePath); err == nil {
				return flagProjectConfigPath, nil
			}
			return "", clierrors.Newf("No metaplay-project.yaml found in '%s'", flagProjectConfigPath).
				WithSuggestion("Run 'metaplay init project' to create one, or specify a different directory with --project")
		} else {
			// Check if the specified file is the config file
			if filepath.Base(flagProjectConfigPath) == metaproj.ConfigFileName {
				return filepath.Dir(flagProjectConfigPath), nil
			}
			return "", clierrors.New("Specified file is not metaplay-project.yaml").
				WithSuggestion("Use --project to specify the directory containing metaplay-project.yaml")
		}
	}

	// Start from the current directory and walk up towards the root
	// until we find metaplay-project.yaml
	currentDir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("failed to get current working directory: %w", err)
	}

	// Convert to absolute path to handle relative paths correctly
	absCurrentDir, err := filepath.Abs(currentDir)
	if err != nil {
		return "", fmt.Errorf("failed to get absolute path: %w", err)
	}

	// Walk up the directory tree to find the metaplay-project.yaml
	for {
		// Check if the config file exists in the current directory
		configFilePath := filepath.Join(absCurrentDir, metaproj.ConfigFileName)
		if _, err := os.Stat(configFilePath); err == nil {
			// Found the config file, return the directory
			log.Debug().Msgf("Found metaplay-project.yaml in directory '%s'", absCurrentDir)

			// Return path relative to the starting directory if possible
			relPath, err := filepath.Rel(currentDir, absCurrentDir)
			if err == nil && !filepath.IsAbs(relPath) {
				return relPath, nil
			}
			return absCurrentDir, nil
		}

		// Get the parent directory
		parentDir := filepath.Dir(absCurrentDir)

		// Check if we've reached the root directory
		if parentDir == absCurrentDir {
			// We've reached the root and didn't find the config file
			return "", clierrors.New("Not in a Metaplay project directory").
				WithCause(errProjectNotFound).
				WithSuggestion("Make sure you are in the right directory, or use --project=<path> to specify the project directory")
		}

		// Move up to the parent directory
		absCurrentDir = parentDir
	}
}

// isDefaultAuthProviderName reports whether providerName names the default
// provider: 'metaplay' and the empty name both do, meaning Metaplay Auth, or the
// provider METAPLAYCLI_AUTH_PROVIDER_FILE replaces it with.
func isDefaultAuthProviderName(providerName string) bool {
	return providerName == "" || providerName == "metaplay"
}

// Get the AuthProvider: either return the project's custom provider (if defined),
// or otherwise use the default Metaplay Auth.
func getAuthProvider(project *metaproj.MetaplayProject, providerName string) (*auth.AuthProviderConfig, error) {
	if isDefaultAuthProviderName(providerName) {
		log.Debug().Msgf("Resolving the default auth provider")
		return auth.NewDefaultAuthProvider()
	} else {
		log.Debug().Msgf("Resolving auth provider '%s'", providerName)
	}

	// Any other name can only come from the project, so there has to be one. Commands
	// reach here with a nil project when run outside a project directory, because
	// tryResolveProject() reports "no project found" as (nil, nil).
	if project == nil {
		return nil, clierrors.Newf("Auth provider '%s' not found", providerName).
			WithDetails("Custom auth providers are defined in metaplay-project.yaml, and no project was found").
			WithSuggestion("Run this in your project directory (or pass --project=<path>), or use the default 'metaplay' provider")
	}

	// If have a project, return its auth provider.
	if project.Config.AuthProviders == nil {
		return nil, clierrors.Newf("Auth provider '%s' not found", providerName).
			WithDetails("Project doesn't define any custom auth providers").
			WithSuggestion("Use the default 'metaplay' provider, or add custom providers to metaplay-project.yaml")
	}

	// An exact id match wins.
	if provider, found := project.Config.AuthProviders[providerName]; found {
		return provider, nil
	}

	// Otherwise fall back to the display name, but only when it identifies exactly one
	// provider. Ranging over the map and taking the first hit would resolve a duplicated
	// name differently from run to run, because Go randomizes map iteration order.
	nameMatches := []string{}
	for providerID, provider := range project.Config.AuthProviders {
		if provider.Name == providerName {
			nameMatches = append(nameMatches, providerID)
		}
	}
	sort.Strings(nameMatches)
	if len(nameMatches) == 1 {
		return project.Config.AuthProviders[nameMatches[0]], nil
	} else if len(nameMatches) > 1 {
		return nil, clierrors.Newf("Auth provider name '%s' is ambiguous", providerName).
			WithDetails(fmt.Sprintf("Providers %v all use this name", nameMatches)).
			WithSuggestion("Name the provider by its id in metaplay-project.yaml instead")
	}

	// Provider not found, return an error.
	existingAuthProviders := []string{}
	for providerID := range project.Config.AuthProviders {
		existingAuthProviders = append(existingAuthProviders, providerID)
	}
	sort.Strings(existingAuthProviders)
	return nil, clierrors.Newf("Auth provider '%s' not found", providerName).
		WithDetails(fmt.Sprintf("Available providers: %v", existingAuthProviders))
}

// Load the metaplay-project.yaml from the specified directory.
func loadProject(projectDir string) (*metaproj.MetaplayProject, error) {
	// Load the project config file.
	projectConfig, err := metaproj.LoadProjectConfigFile(projectDir)
	if err != nil {
		return nil, err
	}
	log.Debug().Msgf("Project config loaded: %#v", projectConfig)
	printProjectLoadWarnings(projectConfig)

	return metaproj.NewMetaplayProject(projectDir, projectConfig)
}

// printProjectLoadWarnings prints warnings found while loading metaplay-project.yaml. They go
// to stderr so they don't end up in output that scripts parse.
func printProjectLoadWarnings(projectConfig *metaproj.ProjectConfig) {
	for _, warning := range projectConfig.LoadWarnings {
		stderrLogger.Warn().Msg(warning)
	}
}

// Try to find the metaplay-project.yaml based on the --project flag, and load
// it if found. Returns nil, nil if not found from the current directory.
// Note: A path given with --project that does not resolve is an error.
func tryResolveProject() (*metaproj.MetaplayProject, error) {
	// Check if we can find the project file.
	projectDir, err := findProjectDirectory()
	if errors.Is(err, errProjectNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	// If found the project file, load it.
	return loadProject(projectDir)
}

// Locate and load the project config file, based on the --project flag.
func resolveProject() (*metaproj.MetaplayProject, error) {
	// Find the path with the project config file.
	projectDir, err := findProjectDirectory()
	if err != nil {
		return nil, err
	}
	log.Debug().Msgf("Project located in directory %s", projectDir)

	return loadProject(projectDir)
}

// Resolve the environment configuration. First, try the project config, if available.
// Otherwise, fetch the information from the portal.
func resolveEnvironment(ctx context.Context, project *metaproj.MetaplayProject, environment string) (*metaproj.ProjectEnvironmentConfig, *auth.TokenSet, error) {
	return resolveEnvironmentValidFor(ctx, project, environment, 0)
}

// resolveEnvironmentValidFor is resolveEnvironment for a caller that holds on to
// the access token: it is refreshed first if it expires within tokenValidFor.
func resolveEnvironmentValidFor(ctx context.Context, project *metaproj.MetaplayProject, environment string, tokenValidFor time.Duration) (*metaproj.ProjectEnvironmentConfig, *auth.TokenSet, error) {
	var envConfig *metaproj.ProjectEnvironmentConfig
	var err error

	// If a metaplay-project.yaml can be located, resolve the environment
	// from the project config.
	if project != nil {
		// If environment not specified, ask it from the user (if in interactive mode).
		if environment == "" {
			// Must be in interactive mode.
			if !tui.IsInteractiveMode() {
				return nil, nil, clierrors.NewUsageError("Target environment must be specified in non-interactive mode").
					WithSuggestion("Provide the environment name as an argument, e.g., 'metaplay <command> nimbly'")
			}

			// Error if no environments in the metaplay-project.yaml.
			if len(project.Config.Environments) == 0 {
				return nil, nil, clierrors.New("No environments found in metaplay-project.yaml").
					WithSuggestion("Run 'metaplay update project-environments' to sync from portal, or create one at https://portal.metaplay.dev")
			}

			// Let the user choose the target environment.
			envConfig, err = tui.ChooseFromListDialog(
				"Select Target Environment",
				project.Config.Environments,
				func(env *metaproj.ProjectEnvironmentConfig) (string, string) {
					desc := fmt.Sprintf("[%s on %s]", env.HumanID, env.StackDomain)
					if len(env.Aliases) > 0 {
						desc += fmt.Sprintf(" (aliases: %s)", strings.Join(env.Aliases, ", "))
					}
					return env.Name, desc
				},
			)
			if err != nil {
				return nil, nil, err
			}

			log.Info().Msgf(" %s %s %s", styles.RenderSuccess("✓"), envConfig.Name, styles.RenderMuted(fmt.Sprintf("[%s on %s]", envConfig.HumanID, envConfig.StackDomain)))
		} else {
			// Find target environment.
			envConfig, err = project.Config.FindEnvironmentConfig(environment)
			if err != nil {
				return nil, nil, err
			}
		}

		// Get auth provider for env.
		authProvider, err := getAuthProvider(project, envConfig.AuthProvider)
		if err != nil {
			return nil, nil, err
		}

		// Ensure the user is logged in.
		tokenSet, err := tui.RequireLoggedInValidFor(ctx, authProvider, tokenValidFor)
		if err != nil {
			return nil, nil, err
		}

		return envConfig, tokenSet, nil
	}

	// If no metaplay-project.yaml can be located, we know we are using the default auth provider.
	// \todo store in project config instead?
	authProvider, err := auth.NewDefaultAuthProvider()
	if err != nil {
		return nil, nil, err
	}

	// Ensure the user is logged in.
	tokenSet, err := tui.RequireLoggedInValidFor(ctx, authProvider, tokenValidFor)
	if err != nil {
		return nil, nil, err
	}

	// If target environment not specified, let user choose from all accessible portal projects
	// and then the project's environments.
	var portalEnv *portalapi.EnvironmentInfo
	portalClient := portalapi.NewClient(tokenSet)
	if environment == "" {
		// Let the user choose from the accessible ones.
		project, err := chooseOrgAndProject(portalClient, "")
		if err != nil {
			return nil, nil, err
		}

		// Fetch all environments of the project.
		environments, err := portalClient.FetchProjectEnvironments(project.HumanID)
		if err != nil {
			return nil, nil, err
		}

		// Must be in interactive mode.
		if !tui.IsInteractiveMode() {
			return nil, nil, clierrors.NewUsageError("Interactive mode required for project selection").
				WithSuggestion("Specify the environment explicitly, or run in an interactive terminal")
		}

		// Error if no environments in portal project.
		if len(environments) == 0 {
			return nil, nil, clierrors.Newf("No accessible environments found for project '%s'", project.Name).
				WithSuggestion("Create an environment at https://portal.metaplay.dev or request access from your team")
		}

		// Let user interactively choose the environment.
		portalEnv, err = tui.ChooseFromListDialog[portalapi.EnvironmentInfo](
			"Select Target Environment",
			environments,
			func(env *portalapi.EnvironmentInfo) (string, string) {
				return env.Name, fmt.Sprintf("[%s on %s]", env.HumanID, env.StackDomain)
			},
		)
		if err != nil {
			return nil, nil, err
		}

		log.Info().Msgf(" %s %s %s", styles.RenderSuccess("✓"), portalEnv.Name, styles.RenderMuted(fmt.Sprintf("[%s on %s]", portalEnv.HumanID, portalEnv.StackDomain)))
	} else {
		// Check that the specified environment ID is a valid human ID.
		if err := metaproj.ValidateEnvironmentID(portalapi.HostingTypeSelfHosted, environment); err != nil {
			return nil, nil, clierrors.WrapUsageError(err, "Invalid environment ID format").
				WithSuggestion("If the name is a custom environment alias, the CLI must be invoked from the folder (or a subfolder) where metaplay-project.yaml is located. Otherwise, use the full environment ID (e.g., 'lovely-wombats-build-nimbly').")
		}

		// Resolve the environment from the portal by its human ID. The same human ID can
		// legitimately exist on multiple stacks (self-hosted environments are unique per
		// stack), and without a metaplay-project.yaml we have no stack domain to filter by,
		// so disambiguate interactively when the portal returns more than one match.
		environments, err := portalClient.FetchEnvironmentsByHumanID(environment, "")
		if err != nil {
			return nil, nil, err
		}

		switch len(environments) {
		case 0:
			return nil, nil, clierrors.Newf("Environment '%s' not found", environment).
				WithSuggestion("Check available environments at https://portal.metaplay.dev")
		case 1:
			portalEnv = &environments[0]
		default:
			if !tui.IsInteractiveMode() {
				return nil, nil, clierrors.Newf("Multiple environments match '%s'", environment).
					WithDetails(fmt.Sprintf("Found %d environments across different stacks", len(environments))).
					WithSuggestion("Run in interactive mode to choose, or invoke the CLI from a project directory whose metaplay-project.yaml pins the stack domain")
			}

			portalEnv, err = tui.ChooseFromListDialog[portalapi.EnvironmentInfo](
				"Select Target Environment",
				environments,
				func(env *portalapi.EnvironmentInfo) (string, string) {
					return env.Name, fmt.Sprintf("[%s on %s]", env.HumanID, env.StackDomain)
				},
			)
			if err != nil {
				return nil, nil, err
			}

			log.Info().Msgf(" %s %s %s", styles.RenderSuccess("✓"), portalEnv.Name, styles.RenderMuted(fmt.Sprintf("[%s on %s]", portalEnv.HumanID, portalEnv.StackDomain)))
		}
	}

	// Convert to ProjectEnvironmentConfig.
	envConfig = &metaproj.ProjectEnvironmentConfig{
		Name:         portalEnv.Name,
		HostingType:  portalEnv.HostingType,
		HumanID:      portalEnv.HumanID,
		StackDomain:  portalEnv.StackDomain,
		Type:         portalEnv.Type,
		AuthProvider: "metaplay",
	}
	return envConfig, tokenSet, nil
}

func fetchAccessibleOrganizations(client *portalapi.Client) ([]portalapi.OrganizationWithProjects, error) {
	orgs, err := client.FetchUserOrgsAndProjects()
	if err != nil {
		return nil, err
	}
	if len(orgs) == 0 {
		return nil, clierrors.New("No accessible organizations found").
			WithSuggestion("Create a new organization at https://portal.metaplay.dev, or request access to an existing one from your team")
	}
	return orgs, nil
}

// Choose target project either with human ID provided (still validated against the portal-returned data) or
// let the user interactively choose from a list of projects fetched from the portal.
func chooseOrgAndProject(portalClient *portalapi.Client, projectID string) (*portalapi.ProjectInfo, error) {
	// Fetch all the available organizations and projects.
	orgsAndProjects, err := fetchAccessibleOrganizations(portalClient)
	if err != nil {
		return nil, err
	}

	// If projectID is specified, find it from the list (or error out).
	if projectID != "" {
		var foundProject *portalapi.ProjectInfo
		for _, org := range orgsAndProjects {
			for _, project := range org.Projects {
				if project.HumanID == projectID {
					foundProject = &project
					break
				}
			}
			if foundProject != nil {
				break
			}
		}

		if foundProject == nil {
			return nil, clierrors.Newf("Project '%s' not found", projectID).
				WithSuggestion("Check the project ID and ensure you have access to it at https://portal.metaplay.dev")
		}

		return foundProject, nil
	} else {
		// Otherwise, let the user choose interactively.
		return tui.ChooseOrgAndProject(orgsAndProjects)
	}
}
