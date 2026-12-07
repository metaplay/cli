/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"fmt"
	"strings"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/adminapi"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
)

// resolveAdminAPIClient resolves the target environment and returns a client for the admin API
// of its game server.
func resolveAdminAPIClient(ctx context.Context, project *metaproj.MetaplayProject, environment string) (*adminapi.Client, *metaproj.ProjectEnvironmentConfig, error) {
	envConfig, tokenSet, err := resolveEnvironment(ctx, project, environment)
	if err != nil {
		return nil, nil, err
	}
	return adminapi.NewClient(tokenSet, envConfig.GetAdminAPIBaseURL()), envConfig, nil
}

// TOOLING POLICY

// toolingResource is a kind of resource that the game server's tooling policy covers, as the
// messages name it.
type toolingResource struct {
	singular string // Eg, "game config"
	plural   string // Eg, "game configs"
	command  string // The command group that manages it, eg, "gameconfig"
}

var gameConfigToolingResource = toolingResource{singular: "game config", plural: "game configs", command: "gameconfig"}

// toolingOperation is an operation subject to the tooling policy.
type toolingOperation int

const (
	// Upload a resource without publishing it.
	toolingOpUpload toolingOperation = iota
	// Upload a resource and publish it.
	toolingOpPublish
	// Publish a resource that is already in the environment. Uploads nothing, so the server
	// checks only the permission to publish.
	toolingOpPublishByID
)

// checkToolingPolicy returns an error if the policy forbids the operation. A nil policy (server
// without one) allows everything.
func checkToolingPolicy(policy *adminapi.ResourcePolicy, op toolingOperation, resource toolingResource) error {
	if policy == nil {
		return nil
	}
	if op != toolingOpPublishByID && !policy.AllowUpload {
		return clierrors.Newf("The game server's policy does not allow uploading %s from tools", resource.plural).
			WithSuggestion(fmt.Sprintf("Upload the %s from the LiveOps Dashboard, or ask the project's admins to change the policy", resource.singular))
	}
	if op != toolingOpUpload && !policy.AllowPublish {
		suggestion := fmt.Sprintf("Upload the %s with 'metaplay %s upload' and then publish it from the LiveOps Dashboard", resource.singular, resource.command)
		if op == toolingOpPublishByID {
			suggestion = fmt.Sprintf("Publish the %s from the LiveOps Dashboard, or ask the project's admins to change the policy", resource.singular)
		}
		return clierrors.Newf("The game server's policy does not allow publishing %s from tools", resource.plural).
			WithSuggestion(suggestion)
	}
	return nil
}

// toolingPublishPrompt returns the text to confirm a publish with, or "" if no confirmation is
// needed. The server's policy decides; a server without a policy always gets a confirmation.
func toolingPublishPrompt(policy *adminapi.ResourcePolicy, resource toolingResource, envName string) string {
	if policy == nil {
		return fmt.Sprintf("This publishes the %s to environment '%s', where it takes effect immediately.", resource.singular, envName)
	}
	if policy.PublishPromptText != nil {
		return strings.TrimSpace(*policy.PublishPromptText)
	}
	return ""
}

// confirmToolingPublish asks the user to confirm a publish with promptText, unless promptText
// is empty or flagYes is set. Returns false if the user declined. Without a terminal to ask on,
// --yes is required.
func confirmToolingPublish(promptText string, resource toolingResource, flagYes bool, interactive bool, ask func(question string) (bool, error)) (bool, error) {
	if promptText == "" || flagYes {
		return true, nil
	}
	if !interactive {
		return false, clierrors.NewUsageError("Publishing requires confirmation, which cannot be asked in non-interactive mode").
			WithSuggestion("Pass --yes to confirm the publish").
			WithDetails(promptText)
	}
	log.Info().Msg(styles.RenderWarning(promptText))
	log.Info().Msg("")
	return ask(fmt.Sprintf("Publish the %s?", resource.singular))
}

// askConfirmDefaultNo asks a yes/no question in the terminal, defaulting to no.
func askConfirmDefaultNo(ctx context.Context) func(question string) (bool, error) {
	return func(question string) (bool, error) {
		return tui.DoConfirmQuestionDefaultNo(ctx, question)
	}
}
