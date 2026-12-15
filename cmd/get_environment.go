/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
)

type environmentCommandFlags struct {
	flagProjectUUID, flagProjectID, flagFormat string
}

type getEnvironmentOpts struct {
	environmentCommandFlags
	argTarget                  string
	flagAvailable, flagDetails bool
}

func init() {
	o := getEnvironmentOpts{}
	cmd := &cobra.Command{
		Use:     "environment [TARGET]",
		Aliases: []string{"env"},
		Short:   "List a project's environments or inspect one",
		Long: renderLong(&o, `
    Without TARGET, list the project's environments with the current status
    of their infrastructure and game server.

    With TARGET, inspect one environment. TARGET is one of:
    - the environment ID, such as 'blue-game-qa'. Within a selected project,
      the part after the project ID ('qa') is enough.
    - the display name, such as "QA East". Letter case is ignored. A name
      needs a selected project.
    - the environment UUID. It needs no project.
    - an alias from metaplay-project.yaml.

    Select the project with --project-id, --project-uuid or --project.
    Otherwise the project in the current directory is used. In a terminal
    without one, choose from a list. With --format=json the command never
    prompts.

    Related commands:
    - 'metaplay get projects' lists the projects and their IDs.
    - 'metaplay get environment-info' reads an environment's details
      directly from the stack named in metaplay-project.yaml.
  `),
		Example: renderExample(`
    # List the environments of a project.
    metaplay get env --project-id blue-game

    # Inspect one environment by ID, by display name or by UUID.
    metaplay get env blue-game-qa
    metaplay get env "QA East" --project-id blue-game
    metaplay get env 22222222-2222-4222-8222-222222222222

    # Add hostnames, ports and region read from the stack.
    metaplay get env blue-game-qa --details

    # List what can be created in the project.
    metaplay get env --project-id blue-game --available
  `),
		Run: runCommand(&o),
	}
	o.register(cmd)
	flags := cmd.Flags()
	flags.BoolVar(&o.flagAvailable, "available", false, "List what can be created, and what blocks the rest, instead of existing environments")
	flags.BoolVar(&o.flagDetails, "details", false, "With TARGET, also read hostnames, ports, region and infrastructure version from the stack")
	getCmd.AddCommand(cmd)
}

func (o *environmentCommandFlags) register(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.Func("project-uuid", "Project `UUID` from 'metaplay get projects --format=json'", environmentSelector(&o.flagProjectUUID, "flag value"))
	flags.FuncP("project", "p", "Project directory `path` containing metaplay-project.yaml", environmentSelector(&flagProjectConfigPath, "flag value"))
	flags.Func("project-id", "Project `ID` from 'metaplay get projects', such as blue-game", environmentSelector(&o.flagProjectID, "flag value"))
	flags.StringVar(&o.flagFormat, "format", "text", "Output format: 'text' or 'json'")
	// Cobra reports invalid flags before Prepare, possibly before parsing --format.
	cmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		if o.flagFormat == "json" || environmentJSONRequested(os.Args[1:]) {
			return reportEnvironmentError(cmd, "json", clierrors.NewUsageError("Invalid flag or flag value: "+err.Error()))
		}
		return err
	})
}

// Catch conflicting repetitions before the flag parser can overwrite a selector.
// The noun names what the flag holds in the error messages.
func environmentSelector(dst *string, noun string) func(string) error {
	return func(value string) error {
		if strings.TrimSpace(value) == "" || strings.HasPrefix(value, "--") {
			return errors.New("missing " + noun)
		}
		if *dst != "" && *dst != value {
			return errors.New("conflicting " + noun + "s")
		}
		*dst = value
		return nil
	}
}

func environmentJSONRequested(args []string) bool {
	for i, s := range args {
		if s == "--" {
			break
		}
		if s == "--format=json" || (s == "--format" && i+1 < len(args) && args[i+1] == "json") {
			return true
		}
	}
	return false
}

// Prepare checks arguments before authentication or any portal requests.
func (o *getEnvironmentOpts) Prepare(cmd *cobra.Command, args []string) error {
	usage := func(message string) error {
		return reportEnvironmentError(cmd, o.flagFormat, clierrors.NewUsageError(message))
	}
	if err := o.validate(cmd); err != nil {
		return err
	}
	if len(args) > 1 || (len(args) == 1 && strings.TrimSpace(args[0]) == "") {
		return usage("Specify at most one non-empty environment target")
	}
	if len(args) == 1 {
		o.argTarget = args[0]
	}
	if o.flagAvailable && o.argTarget != "" {
		return usage("--available applies to the project overview only")
	}
	if o.flagDetails && o.argTarget == "" {
		return usage("--details requires one environment target")
	}
	return nil
}

func (o *environmentCommandFlags) usage(cmd *cobra.Command, message string) error {
	return reportEnvironmentError(cmd, o.flagFormat, clierrors.NewUsageError(message))
}

func (o *environmentCommandFlags) validate(cmd *cobra.Command) error {
	if o.flagFormat != "text" && o.flagFormat != "json" {
		return o.usage(cmd, "Use --format=text or --format=json")
	}
	if cmd.Flags().Changed("project-uuid") && !portalapi.IsValidUUID(o.flagProjectUUID) {
		return o.usage(cmd, "Specify a valid --project-uuid")
	}
	if cmd.Flags().Changed("project-id") && metaproj.ValidateProjectID(o.flagProjectID) != nil {
		return o.usage(cmd, "Specify a valid --project-id")
	}
	return nil
}

// Run keeps prompts and diagnostics out of structured output.
func (o *getEnvironmentOpts) Run(cmd *cobra.Command) error {
	defer environmentOutputMode(o.flagFormat)()
	tokens, err := environmentLogin(cmd, o.flagFormat)
	if err != nil {
		return err
	}
	live, err := resolveLiveTarget(cmd.Context(), portalapi.NewClient(tokens), o.flagProjectUUID, o.flagProjectID, o.argTarget)
	if ctxErr := cmd.Context().Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return reportEnvironmentError(cmd, o.flagFormat, err)
	}
	env := live.Environment
	if env == nil {
		return writeEnvironmentOverview(cmd.OutOrStdout(), live.Project, live.ProjectName, o.flagAvailable, o.flagFormat)
	}
	var details *environmentDetailsOutput
	if o.flagDetails {
		details = readEnvironmentDetails(cmd.Context(), tokens, env)
		if err := cmd.Context().Err(); err != nil {
			return err
		}
	}
	return writeEnvironmentInspection(cmd.OutOrStdout(), env, live.ProjectName, details, o.flagFormat)
}

func environmentOutputMode(format string) func() {
	if format != "json" {
		return func() {}
	}
	interactive, previous := tui.IsInteractiveMode(), log.Logger
	tui.SetInteractiveMode(false)
	log.Logger = stderrLogger
	return func() {
		tui.SetInteractiveMode(interactive)
		log.Logger = previous
	}
}

func environmentLogin(cmd *cobra.Command, format string) (*auth.TokenSet, error) {
	provider, err := auth.NewDefaultAuthProvider()
	if err != nil {
		return nil, reportEnvironmentError(cmd, format, &environmentSelectionError{Code: "AUTH_CONFIG", Message: "Check the configured authentication provider."})
	}
	tokens, err := tui.RequireLoggedIn(cmd.Context(), provider)
	if err != nil {
		if cmd.Context().Err() != nil {
			return nil, err
		}
		return nil, reportEnvironmentError(cmd, format, &environmentSelectionError{Code: "UNAUTHORIZED", Message: "Login required. Run " + provider.LoginCommand() + " and try again."})
	}
	return tokens, nil
}

// Keep raw response bodies, URLs from transport failures and provider messages out of command errors.
type environmentFailure struct {
	Code       string                     `json:"code"`
	Message    string                     `json:"message"`
	Details    *environmentFailureDetails `json:"details,omitempty"`
	NextStep   string                     `json:"nextStep"`
	SupportURL string                     `json:"supportUrl,omitempty"`
	// Names for the choices in Details. Shown to people and kept out of JSON.
	labels []string
}

type environmentFailureDetails struct {
	Quota            *environmentQuotaOutput `json:"quota,omitempty"`
	WaitlistEligible bool                    `json:"waitlistEligible,omitempty"`
	Candidates       *[]string               `json:"candidates,omitempty"`
	ProjectUUID      string                  `json:"projectUuid,omitempty"`
	Reconciled       *bool                   `json:"reconciled,omitempty"`
	Choices          []string                `json:"choices,omitempty"`
	Status           int                     `json:"status,omitempty"`
}

func reportEnvironmentError(cmd *cobra.Command, format string, err error) error {
	// An interrupt in a dialog is not a failed read. Let the caller end as interrupted.
	if errors.Is(err, context.Canceled) {
		return err
	}
	failure := environmentFailure{Code: "PORTAL_ERROR", Message: "Could not read the environment data from the portal.", NextStep: "Check your connection and project access, then try again."}
	usage := clierrors.IsUsageError(err)
	if e, ok := errors.AsType[*environmentSelectionError](err); ok {
		failure.Code = strings.ToUpper(e.Code)
		failure.Message = e.Message
		failure.NextStep = cmp.Or(e.NextStep, "List a project's environments with 'metaplay get env --project-id ID', or specify an environment UUID.")
		failure.labels = e.Labels
		if len(e.Choices) > 0 {
			failure.Details = &environmentFailureDetails{Choices: e.Choices}
		}
		if failure.Code == "UNAUTHORIZED" || failure.Code == "AUTH_CONFIG" {
			failure.NextStep = "Run 'metaplay auth login' and try again."
		}
	} else if usage {
		failure.Code = "INVALID_ARGUMENT"
		failure.Message = err.Error()
		failure.NextStep = "Run '" + cmd.CommandPath() + " --help' for usage details."
	} else if api, ok := errors.AsType[*portalapi.CLIAPIError](err); ok {
		failure.Code = api.Code
		failure.Details = &environmentFailureDetails{Status: api.HTTPError.StatusCode}
		switch api.Code {
		case "UNAUTHORIZED":
			failure.NextStep = "Run 'metaplay auth login' and try again."
		case "AGREEMENT_REQUIRED":
			failure.NextStep = "Review the required agreements in the portal."
		case "FORBIDDEN", "PROJECT_NOT_FOUND", "ENVIRONMENT_NOT_FOUND":
			failure.NextStep = "Check the target and your access in the portal."
		}
		if api.SupportUrl != nil {
			failure.SupportURL = safeEnvironmentSupportURL(*api.SupportUrl)
		}
	} else if cliErr, ok := clierrors.AsCLIError(err); ok {
		failure.Code = "PROJECT_UNAVAILABLE"
		failure.Message = "Could not select an accessible project."
		// A message without a cause was written for people and holds no transport detail.
		if cliErr.Cause == nil && cliErr.Message != "" {
			failure.Message = strings.TrimRight(cliErr.Message, ".") + "."
		}
		failure.NextStep = "Check the project ID and your access with 'metaplay get projects'."
	}
	return writeEnvironmentFailure(cmd, format, failure, usage)
}

func writeEnvironmentFailure(cmd *cobra.Command, format string, failure environmentFailure, usage bool) error {
	if format == "json" {
		if encodeErr := json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
			Error environmentFailure `json:"error"`
		}{failure}); encodeErr != nil {
			return fmt.Errorf("write environment error: %w", encodeErr)
		}
	}
	display := clierrors.New(failure.Message).WithSuggestion(failure.NextStep)
	if usage {
		display.Code = clierrors.ExitUsage
	}
	// People pick by name. The exact identifiers stay in the JSON document.
	display = display.WithDetails(failure.labels...)
	if failure.SupportURL != "" {
		display = display.WithDetails(failure.SupportURL)
	}
	return display
}

func safeEnvironmentSupportURL(raw string) string {
	u, err := url.Parse(raw)
	portal, baseErr := url.Parse(common.PortalBaseURL)
	if err != nil || baseErr != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || (u.Host != portal.Host && u.Host != "support.metaplay.io") || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	return u.String()
}
