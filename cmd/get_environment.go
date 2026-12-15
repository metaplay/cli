/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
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
		Short:   "List live project environments or inspect one environment",
		Long: renderLong(&o, `
    Show live infrastructure and game server status from the Portal.
    With a target, inspect one environment by UUID, human ID, name or local alias.
    An environment UUID works without a checkout. Local aliases are checked
    against the Portal before use.

    Select a project by UUID, human ID or --project path. Otherwise use the
    current checkout or choose interactively. JSON mode never prompts.
    Use 'get environment-info' for direct access without Portal discovery.
  `),
		Example: renderExample(`
    metaplay get env --project-id blue-game
    metaplay get env --project-uuid 11111111-1111-4111-8111-111111111111 --available --format=json
    metaplay get environment 22222222-2222-4222-8222-222222222222 --details
  `),
		Run: runCommand(&o),
	}
	o.register(cmd)
	flags := cmd.Flags()
	flags.BoolVar(&o.flagAvailable, "available", false, "Show available capacity and blockers instead of existing environments")
	flags.BoolVar(&o.flagDetails, "details", false, "Read additional infrastructure data from the target stack")
	getCmd.AddCommand(cmd)
}

func (o *environmentCommandFlags) register(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.Func("project-uuid", "Project `UUID` from get projects --format=json", environmentSelector(&o.flagProjectUUID))
	flags.FuncP("project", "p", "Project directory `path` containing metaplay-project.yaml", environmentSelector(&flagProjectConfigPath))
	flags.Func("project-id", "Human-readable project `ID`", environmentSelector(&o.flagProjectID))
	flags.StringVar(&o.flagFormat, "format", "text", "Output format (text or json)")
	// Cobra reports invalid flags before Prepare, possibly before parsing --format.
	cmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		if o.flagFormat == "json" || environmentJSONRequested(os.Args[1:]) {
			return reportEnvironmentError(cmd, "json", clierrors.NewUsageError("Invalid flag or missing flag value"))
		}
		return err
	})
}

// Catch conflicting repetitions before the flag parser can overwrite a selector.
func environmentSelector(dst *string) func(string) error {
	return func(value string) error {
		if strings.TrimSpace(value) == "" || strings.HasPrefix(value, "--") {
			return errors.New("missing flag value")
		}
		if *dst != "" && *dst != value {
			return errors.New("conflicting flag values")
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

// Prepare checks arguments before authentication or any Portal requests.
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

func (o *environmentCommandFlags) validate(cmd *cobra.Command) error {
	usage := func(message string) error {
		return reportEnvironmentError(cmd, o.flagFormat, clierrors.NewUsageError(message))
	}
	if o.flagFormat != "text" && o.flagFormat != "json" {
		return usage("Use --format=text or --format=json")
	}
	if cmd.Flags().Changed("project-uuid") && !portalapi.IsValidUUID(o.flagProjectUUID) {
		return usage("Specify a valid --project-uuid")
	}
	if cmd.Flags().Changed("project-id") && metaproj.ValidateProjectID(o.flagProjectID) != nil {
		return usage("Specify a valid --project-id")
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
	project, env, err := resolveLiveEnvironment(cmd.Context(), portalapi.NewClient(tokens), o.flagProjectUUID, o.flagProjectID, o.argTarget)
	if ctxErr := cmd.Context().Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return reportEnvironmentError(cmd, o.flagFormat, err)
	}
	if env == nil {
		return writeEnvironmentOverview(cmd.OutOrStdout(), project, o.flagAvailable, o.flagFormat)
	}
	var details *environmentDetailsOutput
	if o.flagDetails {
		details = readEnvironmentDetails(cmd.Context(), tokens, env)
		if err := cmd.Context().Err(); err != nil {
			return err
		}
	}
	return writeEnvironmentInspection(cmd.OutOrStdout(), env, details, o.flagFormat)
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
	failure := environmentFailure{Code: "PORTAL_ERROR", Message: "Could not read the environment data from the Portal.", NextStep: "Check your connection and project access, then try again."}
	usage := clierrors.IsUsageError(err)
	if e, ok := errors.AsType[*environmentSelectionError](err); ok {
		failure.Code = strings.ToUpper(e.Code)
		failure.Message = e.Message
		failure.NextStep = "Check the target with metaplay get projects --format=json or specify an environment UUID."
		if len(e.Choices) > 0 {
			failure.Details = &environmentFailureDetails{Choices: e.Choices}
		}
		if failure.Code == "UNAUTHORIZED" || failure.Code == "AUTH_CONFIG" {
			failure.NextStep = "Run metaplay auth login before retrying."
		}
	} else if usage {
		failure.Code = "INVALID_ARGUMENT"
		failure.Message = err.Error()
		failure.NextStep = "See " + cmd.CommandPath() + " --help."
	} else if api, ok := errors.AsType[*portalapi.CLIAPIError](err); ok {
		failure.Code = api.Code
		failure.Details = &environmentFailureDetails{Status: api.HTTPError.StatusCode}
		switch api.Code {
		case "UNAUTHORIZED":
			failure.NextStep = "Run metaplay auth login and try again."
		case "AGREEMENT_REQUIRED":
			failure.NextStep = "Review the required agreements in the Portal."
		case "FORBIDDEN", "PROJECT_NOT_FOUND", "ENVIRONMENT_NOT_FOUND":
			failure.NextStep = "Check the target and your access in the Portal."
		}
		if api.SupportUrl != nil {
			failure.SupportURL = safeEnvironmentSupportURL(*api.SupportUrl)
		}
	} else if _, ok := clierrors.AsCLIError(err); ok {
		failure.Code = "PROJECT_UNAVAILABLE"
		failure.Message = "Could not select an accessible project."
		failure.NextStep = "Check your project ID and access with metaplay get projects."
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
	if failure.Details != nil && len(failure.Details.Choices) > 0 {
		display = display.WithDetails("Choices: " + strings.Join(failure.Details.Choices, ", "))
	}
	if failure.Details != nil && failure.Details.Candidates != nil {
		for _, id := range *failure.Details.Candidates {
			display = display.WithDetails("Possible match: metaplay get env " + id)
		}
	}
	if failure.Details != nil && failure.Details.Quota != nil {
		display = display.WithDetails(failure.Details.Quota.text())
	}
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
