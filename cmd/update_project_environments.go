/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// Command for updating the project's environments from the portal, using the projectID (human ID) specified
// in the YAML file: the 'environments' section in the 'metaplay-project.yaml', and the game client's
// environment configs.
type updateProjectEnvironmentsOpts struct {
}

func init() {
	o := updateProjectEnvironmentsOpts{}

	cmd := &cobra.Command{
		Use:     "project-environments [flags]",
		Aliases: []string{"project-envs"},
		Short:   "Update the project's environments in the metaplay-project.yaml and the game client",
		Run:     runCommand(&o),
		Long: renderLong(&o, `
			Update the project's environments from the Metaplay Portal. Run this after adding or changing an
			environment, and commit the files it changes.

			It updates two files:
			- metaplay-project.yaml: the 'environments' section.
			- The game client's EnvironmentConfigs.json: the cloud environments the client can connect to.
			  In a Unity project it is ProjectSettings/Metaplay/EnvironmentConfigs.json. A project with no
			  such file, such as one with only a web client, is left as it is: the command creates no file.

			The environment configs need Metaplay SDK Release 32 or later, and change like this:
			- An environment with no entry gets a new one, with the environment's human ID as its Id.
			- An existing entry gets its connection and admin API settings, and its display name, updated.
			  Its other settings, such as log levels and your game's own fields, are kept.
			- An entry in the format from before Release 34 that points to the environment's game server
			  takes the environment's human ID as its Id. If an entry with the human ID also exists, neither
			  is changed and the environment is reported, so you can remove the one you do not need.
			- With Release 32 or 33, an entry's Id is the environment's name, as those releases expect.
			- An environment whose config is not available is reported and its entry is left as it is.
			  Other entries, such as offline and localhost, are not changed. No entry is ever removed.

			In Unity, close the Environment Configs window before running this, or click its 'Refresh Editor
			From File' button afterwards. Otherwise the window can save its own copy over the file.

			Related commands:
			- 'metaplay deploy server' ...
		`),
		Example: renderExample(`
			# Update the project environments from the portal.
			metaplay update project-environments
		`),
	}

	updateCmd.AddCommand(cmd)
}

func (o *updateProjectEnvironmentsOpts) Prepare(cmd *cobra.Command, args []string) error {
	return nil
}

func (o *updateProjectEnvironmentsOpts) Run(cmd *cobra.Command) error {
	// Try to resolve the project & auth provider.
	project, err := resolveProject()
	if err != nil {
		return err
	}

	// Always use Metaplay Auth for project initialization.
	authProvider, err := getAuthProvider(project, "metaplay")
	if err != nil {
		return err
	}

	// Ensure the user is logged in.
	tokenSet, err := tui.RequireLoggedIn(cmd.Context(), authProvider)
	if err != nil {
		return err
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle("Update Environments from Portal"))
	log.Info().Msg("")

	portalClient := portalapi.NewClient(tokenSet)
	if err := o.syncProjectEnvironments(project, portalClient); err != nil {
		return err
	}
	return updateEnvironmentConfigs(cmd.Context(), project, portalClient)
}

func (o *updateProjectEnvironmentsOpts) syncProjectEnvironments(project *metaproj.MetaplayProject, portalClient *portalapi.Client) error {
	projectEnvironments, err := portalClient.FetchProjectEnvironments(project.Config.ProjectHumanID)
	if err != nil {
		return fmt.Errorf("failed to fetch project environments from the portal: %w", err)
	}
	log.Debug().Msgf("Found following environments for project: %+v", projectEnvironments)

	// Update the environments in metaplay-project.yaml.
	err = o.updateProjectConfigEnvironments(project, projectEnvironments)
	if err != nil {
		return err
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderSuccess("✅ Successfully updated environments!"))
	return nil
}

// Update the metaplay-project.yaml to be up-to-date with newEnvironments.
// Use goccy/go-yaml for minimally editing the file, i.e., to retain ordering, comments,
// and whitespace in the untouched parts of the file.
func (o *updateProjectEnvironmentsOpts) updateProjectConfigEnvironments(project *metaproj.MetaplayProject, newPortalEnvironments []portalapi.EnvironmentInfo) error {
	// The Portal only returns visible environments. Absence says nothing
	// about whether a local entry is still in use.
	if len(newPortalEnvironments) == 0 {
		log.Info().Msg("No visible environments. Project config left unchanged.")
		return nil
	}
	// Load the existing YAML file
	projectConfigFilePath := filepath.Join(project.RelativeDir, metaproj.ConfigFileName)
	configFileBytes, err := os.ReadFile(projectConfigFilePath)
	if err != nil {
		return fmt.Errorf("failed to read project config file: %w", err)
	}

	root, err := parser.ParseBytes(configFileBytes, parser.ParseComments)
	if err != nil {
		return fmt.Errorf("parse project config: %w", err)
	}

	// Find the 'environments' node -- should be an array but can also be null
	envsPath, err := yaml.PathString("$.environments")
	if err != nil {
		return fmt.Errorf("failed to create environments path: %w", err)
	}

	// Get the environments node
	envsNode, err := envsPath.FilterFile(root)
	if err != nil {
		return fmt.Errorf("failed to find 'environments' in metaplay-project.yaml: %w", err)
	}

	// Handle the case where environments exists but is null/empty (e.g., "environments:" with no value).
	// This happens with projects that have no environments in them.
	if _, isNull := envsNode.(*ast.NullNode); isNull {
		// Replace the null node with an empty sequence
		if err := envsPath.ReplaceWithReader(root, strings.NewReader("[]")); err != nil {
			return fmt.Errorf("failed to replace null 'environments' with empty sequence: %w", err)
		}
		// Re-fetch the environments node after replacement
		envsNode, err = envsPath.FilterFile(root)
		if err != nil {
			return fmt.Errorf("failed to find node 'environments' after replacement: %w", err)
		}
	}

	// Cast to sequence node (now guaranteed to be valid after null handling above)
	envsSeqNode, ok := envsNode.(*ast.SequenceNode)
	if !ok {
		return fmt.Errorf("the 'environments' node in metaplay-project.yaml is not a valid sequence")
	}

	// Ensure block-style output (not flow-style like []) when there are environments to add.
	// This handles the case where the YAML file already has "environments: []".
	// Also fix indentation when converting from flow-style to block-style.
	if envsSeqNode.IsFlowStyle {
		envsSeqNode.IsFlowStyle = false
		// Reset the Start token position to fix indentation (2 spaces indent)
		if envsSeqNode.Start != nil {
			envsSeqNode.Start.Position.Column = 3
			envsSeqNode.Start.Position.IndentNum = 2
		}
	}

	type key struct{ id, stack string }
	local := make(map[key]*ast.MappingNode)
	for i, node := range envsSeqNode.Values {
		mapping, ok := node.(*ast.MappingNode)
		if !ok {
			return fmt.Errorf("invalid environment at index %d", i)
		}
		var env metaproj.ProjectEnvironmentConfig
		if err := yaml.NodeToValue(mapping, &env); err != nil {
			return fmt.Errorf("read environment at index %d: %w", i, err)
		}
		k := key{env.HumanID, portalapi.StackDomainKey(env.StackDomain)}
		if env.HumanID == "" || env.StackDomain == "" {
			return fmt.Errorf("environment at index %d requires humanId and stackDomain", i)
		}
		if local[k] != nil {
			return fmt.Errorf("multiple local environments match %q on stack %q", env.HumanID, env.StackDomain)
		}
		local[k] = mapping
	}

	for _, portalEnv := range newPortalEnvironments {
		// Initialize new project environment config (with fresh information from portal).
		newEnvConfig := metaproj.ProjectEnvironmentConfig{
			Name:        portalEnv.Name,
			HostingType: portalEnv.HostingType,
			HumanID:     portalEnv.HumanID,
			StackDomain: portalEnv.StackDomain,
			Type:        portalEnv.Type,
		}

		// Convert environment info to YAML.
		envYAML, err := yaml.Marshal(newEnvConfig)
		if err != nil {
			return fmt.Errorf("failed to marshal environment info to YAML: %w", err)
		}

		// Parse environment YAML to AST.
		envAST, err := parser.ParseBytes(envYAML, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("failed to parse environment info to AST: %w", err)
		}

		fresh := envAST.Docs[0].Body.(*ast.MappingNode)
		existing := local[key{portalEnv.HumanID, portalapi.StackDomainKey(portalEnv.StackDomain)}]
		if existing == nil {
			envsSeqNode.Values = append(envsSeqNode.Values, fresh)
			log.Info().Msgf("%s Add environment %s on %s", styles.RenderSuccess("+"), portalEnv.HumanID, portalEnv.StackDomain)
			continue
		}

		// Keep local keys and comments, including comments on changed scalars.
		fields := make(map[string]*ast.MappingValueNode)
		for _, old := range existing.Values {
			fields[old.Key.GetToken().Value] = old
		}
		fresh.AddColumn(existing.Values[0].Key.GetToken().Position.Column - fresh.Values[0].Key.GetToken().Position.Column)
		for _, field := range fresh.Values {
			old := fields[field.Key.GetToken().Value]
			if old == nil {
				existing.Values = append(existing.Values, field)
			} else if old.Value.GetToken().Value != field.Value.GetToken().Value {
				if err := field.Value.SetComment(old.Value.GetComment()); err != nil {
					return err
				}
				old.Value = field.Value
			}
		}
		log.Info().Msgf("%s Update environment %s on %s", styles.RenderSuccess("*"), portalEnv.HumanID, portalEnv.StackDomain)
	}

	// Write the updated YAML back to the file
	updated := []byte(root.String())
	if err := metaproj.ValidateEnvironmentUpdate(updated); err != nil {
		return fmt.Errorf("invalid environment update, project file left unchanged: %w", err)
	}
	if err := os.WriteFile(projectConfigFilePath, updated, 0644); err != nil {
		return fmt.Errorf("failed to write updated config: %w", err)
	}

	log.Info().Msg("")
	log.Info().Msgf("%s Updated environments in %s", styles.RenderSuccess("✓"), styles.RenderTechnical("metaplay-project.yaml"))

	return nil
}
