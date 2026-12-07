/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/go-resty/resty/v2"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/metahttp"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
)

// Value of the 'client' query parameter in game config uploads and publishes. A request that
// names its client is subject to the server's tooling policy.
const gameConfigClientName = "metaplay-cli"

// gameConfigAdminClient makes the game config requests to an environment's admin API.
type gameConfigAdminClient struct {
	// Client for reads, which retries transient failures.
	reader *resty.Client
	// Client for uploads and publishes, which does not retry: a request that failed with a
	// server error may still have taken effect, and repeating a publish is not harmless.
	writer *resty.Client
}

func newGameConfigAdminClient(tokenSet *auth.TokenSet, baseURL string) *gameConfigAdminClient {
	return &gameConfigAdminClient{
		reader: metahttp.NewJSONClient(tokenSet, baseURL).Resty,
		writer: metahttp.NewJSONClient(tokenSet, baseURL).Resty.SetRetryCount(0),
	}
}

// resolveGameConfigAdminClient resolves the target environment and returns a client for its
// admin API.
func resolveGameConfigAdminClient(ctx context.Context, project *metaproj.MetaplayProject, environment string) (*gameConfigAdminClient, *metaproj.ProjectEnvironmentConfig, error) {
	envConfig, tokenSet, err := resolveEnvironment(ctx, project, environment)
	if err != nil {
		return nil, nil, err
	}
	return newGameConfigAdminClient(tokenSet, getAdminAPIBaseURL(envConfig)), envConfig, nil
}

// adminAPIError returns an error for a failed admin API response. The server reports errors
// as {"error":{"message":"...","details":"..."}}; other bodies are shown as they are.
func adminAPIError(action string, resp *resty.Response) error {
	var body struct {
		Error struct {
			Message string `json:"message"`
			Details string `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(resp.Body(), &body); err == nil && body.Error.Message != "" {
		cliErr := clierrors.Newf("%s: %s", action, body.Error.Message)
		if body.Error.Details != "" {
			cliErr = cliErr.WithDetails(body.Error.Details)
		}
		return cliErr
	}

	cliErr := clierrors.Newf("%s: the server responded with status %d", action, resp.StatusCode())
	if text := strings.TrimSpace(resp.String()); text != "" {
		const maxLength = 1000
		if len(text) > maxLength {
			text = text[:maxLength] + "..."
		}
		cliErr = cliErr.WithDetails(text)
	}
	switch resp.StatusCode() {
	case http.StatusUnauthorized, http.StatusForbidden:
		cliErr = cliErr.WithSuggestion("Check that you have the permissions to manage game configs in this environment")
	}
	return cliErr
}

// GAME CONFIG POLICY

// gameConfigPolicy is the game server's policy on what tools may do to game configs.
type gameConfigPolicy struct {
	AllowUpload       bool    `json:"allowUpload"`
	AllowPublish      bool    `json:"allowPublish"`
	PublishPromptText *string `json:"publishPromptText"`

	// Name of the policy in messages. Empty means "tooling policy". Set to "game config policy"
	// for the Unity editor policy that older servers report.
	name string
}

// The game config policy for the Unity editor, which servers from before the tooling policy
// report. They enforce it only on uploads from the editor, so the CLI applies it itself.
type gameConfigEditorPolicy struct {
	AllowUploadFromEditor  bool    `json:"allowUploadFromEditor"`
	AllowPublishFromEditor bool    `json:"allowPublishFromEditor"`
	PublishPromptText      *string `json:"publishPromptText"`
}

// fetchGameConfigPolicy returns the server's game config policy for tools, or nil if the server
// reports none. Servers from before the tooling policy (api/config/tooling) report the Unity
// editor policy (api/config/unityEditor) instead, which is used in its place.
func fetchGameConfigPolicy(ctx context.Context, client *gameConfigAdminClient) (*gameConfigPolicy, error) {
	var tooling struct {
		GameConfigPolicy *gameConfigPolicy `json:"gameConfigPolicy"`
	}
	found, err := fetchPolicyEndpoint(ctx, client, "/api/config/tooling", "tooling policy", &tooling)
	if err != nil {
		return nil, err
	}
	if found {
		return tooling.GameConfigPolicy, nil
	}

	log.Debug().Msg("The game server has no tooling policy (older SDK version); using its Unity editor policy")
	var editor struct {
		GameConfigPolicy *gameConfigEditorPolicy `json:"gameConfigPolicy"`
	}
	found, err = fetchPolicyEndpoint(ctx, client, "/api/config/unityEditor", "Unity editor policy", &editor)
	if err != nil {
		return nil, err
	}
	if !found || editor.GameConfigPolicy == nil {
		log.Debug().Msg("The game server has no game config policy; skipping the policy check")
		return nil, nil
	}
	return &gameConfigPolicy{
		AllowUpload:       editor.GameConfigPolicy.AllowUploadFromEditor,
		AllowPublish:      editor.GameConfigPolicy.AllowPublishFromEditor,
		PublishPromptText: editor.GameConfigPolicy.PublishPromptText,
		name:              "game config policy",
	}, nil
}

// fetchPolicyEndpoint fetches a policy endpoint into result. Returns false if the server does
// not have the endpoint (404).
func fetchPolicyEndpoint(ctx context.Context, client *gameConfigAdminClient, path string, policyName string, result any) (bool, error) {
	resp, err := client.reader.R().SetContext(ctx).Get(path)
	if err != nil {
		return false, clierrors.Wrapf(err, "Failed to fetch the game server's %s", policyName)
	}
	if resp.StatusCode() == http.StatusNotFound {
		return false, nil
	}
	if resp.IsError() {
		return false, adminAPIError(fmt.Sprintf("Failed to fetch the game server's %s", policyName), resp)
	}
	if err := json.Unmarshal(resp.Body(), result); err != nil {
		return false, clierrors.Wrapf(err, "Failed to parse the game server's %s", policyName)
	}
	return true, nil
}

// gameConfigOperation is an operation subject to the game config policy.
type gameConfigOperation int

const (
	// Upload an archive without publishing it.
	gameConfigOpUpload gameConfigOperation = iota
	// Upload an archive and publish it.
	gameConfigOpPublish
	// Publish a game config that is already in the environment. Uploads nothing, so the server
	// checks only the permission to publish.
	gameConfigOpPublishByID
)

// checkGameConfigPolicy returns an error if the policy forbids the operation. A nil policy
// (server without one) allows everything.
func checkGameConfigPolicy(policy *gameConfigPolicy, op gameConfigOperation) error {
	if policy == nil {
		return nil
	}
	name := policy.name
	if name == "" {
		name = "tooling policy"
	}
	if op != gameConfigOpPublishByID && !policy.AllowUpload {
		return clierrors.Newf("The game server's %s does not allow uploading game configs from tools", name).
			WithSuggestion("Upload the game config from the LiveOps Dashboard, or ask the project's admins to change the policy")
	}
	if op != gameConfigOpUpload && !policy.AllowPublish {
		return clierrors.Newf("The game server's %s does not allow publishing game configs from tools", name).
			WithSuggestion("Upload the game config with 'metaplay gameconfig upload' and then publish it from the LiveOps Dashboard")
	}
	return nil
}

// gameConfigPublishPrompt returns the text to confirm a publish with, or "" if no confirmation
// is needed. The server's policy decides; a server without a policy always gets a confirmation.
func gameConfigPublishPrompt(policy *gameConfigPolicy, envName string) string {
	if policy == nil {
		return fmt.Sprintf("This publishes the game config to environment '%s', where it takes effect immediately.", envName)
	}
	if policy.PublishPromptText != nil {
		return strings.TrimSpace(*policy.PublishPromptText)
	}
	return ""
}

// confirmGameConfigPublish asks the user to confirm a publish with promptText, unless promptText
// is empty or flagYes is set. Returns false if the user declined. Without a terminal to ask on,
// --yes is required.
func confirmGameConfigPublish(promptText string, flagYes bool, interactive bool, ask func(question string) (bool, error)) (bool, error) {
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
	return ask("Publish the game config?")
}

// askConfirmGameConfigPublish asks a yes/no question in the terminal, defaulting to no.
func askConfirmGameConfigPublish(ctx context.Context) func(question string) (bool, error) {
	return func(question string) (bool, error) {
		return tui.DoConfirmQuestionDefaultNo(ctx, question)
	}
}

// GAME CONFIG REQUESTS

// gameConfigEntry is a game config in an environment, as listed by the admin API. The
// timestamps and status are kept raw, so that a format change does not break listing.
type gameConfigEntry struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	IsActive         bool            `json:"isActive"`
	IsArchived       bool            `json:"isArchived"`
	BestEffortStatus json.RawMessage `json:"bestEffortStatus"`
	BuildStartedAt   json.RawMessage `json:"buildStartedAt"`
	PublishedAt      json.RawMessage `json:"publishedAt"`
}

// listGameConfigs returns the game configs in the environment.
func listGameConfigs(ctx context.Context, client *gameConfigAdminClient, showArchived bool) ([]gameConfigEntry, error) {
	req := client.reader.R().SetContext(ctx)
	if showArchived {
		req.SetQueryParam("showArchived", "true")
	}
	resp, err := req.Get("/api/gameConfig")
	if err != nil {
		return nil, clierrors.Wrap(err, "Failed to list game configs")
	}
	if resp.IsError() {
		return nil, adminAPIError("Failed to list game configs", resp)
	}
	var entries []gameConfigEntry
	if err := json.Unmarshal(resp.Body(), &entries); err != nil {
		return nil, clierrors.Wrap(err, "Failed to parse the list of game configs")
	}
	return entries, nil
}

// gameConfigUploadParams are the options of a game config archive upload.
type gameConfigUploadParams struct {
	name                 string
	description          string
	publish              bool // Set the uploaded game config as the active one
	kickConnectedClients bool // Only used when publishing
}

// uploadGameConfig uploads a game config archive and returns the new game config's id. When
// params.publish is set, the upload is also published. 'parentMustMatchActive' only affects
// partial builds, which carry a parent config id; an archive built from local sources has none.
func uploadGameConfig(ctx context.Context, client *gameConfigAdminClient, archive []byte, params gameConfigUploadParams) (string, error) {
	query := url.Values{}
	query.Set("client", gameConfigClientName)
	query.Set("setAsActive", strconv.FormatBool(params.publish))
	if params.publish {
		query.Set("parentMustMatchActive", "true")
		query.Set("kickConnectedClients", strconv.FormatBool(params.kickConnectedClients))
	}
	if params.name != "" {
		query.Set("name", params.name)
	}
	if params.description != "" {
		query.Set("description", params.description)
	}

	action := "Failed to upload the game config"
	if params.publish {
		action = "Failed to publish the game config"
	}

	resp, err := client.writer.R().
		SetContext(ctx).
		SetQueryParamsFromValues(query).
		SetHeader("Content-Type", "application/octet-stream").
		SetBody(archive).
		Post("/api/gameConfig")
	if err != nil {
		return "", clierrors.Wrap(err, action)
	}
	if resp.IsError() {
		return "", adminAPIError(action, resp)
	}

	var body struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.Body(), &body); err != nil || body.ID == "" {
		return "", clierrors.Newf("%s: unexpected response from the server", action).
			WithDetails(strings.TrimSpace(resp.String()))
	}
	return body.ID, nil
}

// publishGameConfigByID publishes a game config that is already in the environment.
func publishGameConfigByID(ctx context.Context, client *gameConfigAdminClient, id string, kickConnectedClients bool) error {
	resp, err := client.writer.R().
		SetContext(ctx).
		SetQueryParam("client", gameConfigClientName).
		SetQueryParam("kickConnectedClients", strconv.FormatBool(kickConnectedClients)).
		SetHeader("Content-Type", "application/json").
		SetBody(map[string]string{"id": id}).
		Post("/api/gameConfig/publish")
	if err != nil {
		return clierrors.Wrap(err, "Failed to publish the game config")
	}
	if resp.IsError() {
		return adminAPIError("Failed to publish the game config", resp)
	}
	return nil
}

// Id the admin API accepts for the active game config.
const activeGameConfigID = "$active"

// downloadGameConfig downloads a game config archive. id is a game config id, or
// activeGameConfigID. Returns the archive and the id of the downloaded game config.
func downloadGameConfig(ctx context.Context, client *gameConfigAdminClient, id string) ([]byte, string, error) {
	resp, err := client.reader.R().
		SetContext(ctx).
		SetHeader("accept", "application/octet-stream").
		Get("/api/gameConfig/" + url.PathEscape(id) + "/download")
	if err != nil {
		return nil, "", clierrors.Wrap(err, "Failed to download the game config")
	}
	if resp.IsError() {
		return nil, "", adminAPIError("Failed to download the game config", resp)
	}
	return resp.Body(), resp.Header().Get("GameConfig-Id"), nil
}

// readGameConfigArchive reads a game config archive file to upload.
func readGameConfigArchive(path string) ([]byte, error) {
	archive, err := os.ReadFile(path)
	if err != nil {
		return nil, clierrors.Wrapf(err, "Failed to read game config archive '%s'", path).
			WithSuggestion("Build the archive with 'metaplay gameconfig build', or give the path of an archive")
	}
	if len(archive) == 0 {
		return nil, clierrors.Newf("Game config archive '%s' is empty", path)
	}
	return archive, nil
}

// resolveGameConfigUploadFile returns the archive file to upload: fileArg if given, otherwise
// the project's static archive.
func resolveGameConfigUploadFile(project *metaproj.MetaplayProject, fileArg string) (string, error) {
	if fileArg != "" {
		return absGameConfigPath(fileArg)
	}
	if project == nil {
		return "", clierrors.NewUsageError("No game config archive given, and no metaplay-project.yaml found to find the default archive from").
			WithSuggestion("Give the path of the archive as FILE, or run the command in a Metaplay project")
	}
	return resolveGameConfigStaticArchive(project, "")
}
