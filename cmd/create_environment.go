/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
)

type createEnvironmentOpts struct {
	environmentCommandFlags
	flagOption, flagName string
	flagYes              bool
}

func init() {
	create := &cobra.Command{Use: "create", Short: "Create cloud resources", GroupID: "manage"}
	rootCmd.AddCommand(create)
	o := createEnvironmentOpts{}
	cmd := &cobra.Command{
		Use: "environment", Aliases: []string{"env"},
		Short: "Create a cloud environment in a project",
		Long: renderLong(&o, `
    Create a cloud environment for a project from what the project's plan
    still has available.

    In a terminal, the command asks for the project, the kind of environment
    and a display name, then asks you to confirm. Flags answer the questions
    in advance.

    An option is named by its family and size, such as development-small.
    'metaplay get env --available' lists the options of a project.

    The command returns once provisioning has started. Provisioning
    continues in the background and can take 10–15 minutes.
    metaplay-project.yaml is left untouched. When the environment is ready,
    run 'metaplay update project-environments' in the project directory.

    Outside a terminal, and with --format=json, the command never prompts:
    specify a project, --option, --name and --yes.
  `),
		Example: renderExample(`
    # Answer the questions in a terminal.
    metaplay create env --project-id blue-game

    # Create without prompts.
    metaplay create env --project-id blue-game --option development-small --name "QA East" --yes

    # In a script, select by UUID and read the JSON receipt.
    metaplay create env --project-uuid "$PROJECT_UUID" --option development-small --name "QA East" --yes --format=json
  `),
		Run: runCommand(&o),
	}
	o.register(cmd)
	flags := cmd.Flags()
	flags.Func("option", "Option `LABEL` to create, such as development-small (see 'metaplay get env --available')", environmentSelector(&o.flagOption, "option"))
	flags.Func("name", "Display `name` of the new environment, such as \"QA East\"", func(value string) error {
		if strings.TrimSpace(value) == "" {
			return errors.New("missing name")
		}
		// A separate flag after --name may be a request for help. Require
		// the unambiguous --name=-example form for names starting with a dash.
		if strings.HasPrefix(value, "-") {
			for i, arg := range os.Args {
				if arg == "--name" && i+1 < len(os.Args) && os.Args[i+1] == value {
					return errors.New("use --name=VALUE for a name starting with a dash")
				}
			}
		}
		if o.flagName != "" && o.flagName != value {
			return errors.New("conflicting names")
		}
		o.flagName = value
		return nil
	})
	flags.BoolVar(&o.flagYes, "yes", false, "Create without asking for confirmation")
	create.AddCommand(cmd)
}

func environmentInteractive(format string) bool {
	return format != "json" && tui.IsInteractiveTerminal(os.Stdin) && tui.IsInteractiveTerminal(os.Stderr)
}

// Prepare requires explicit consent and a complete selection for unattended use.
func (o *createEnvironmentOpts) Prepare(cmd *cobra.Command, args []string) error {
	if err := o.validate(cmd); err != nil {
		return err
	}
	if len(args) != 0 {
		return o.usage(cmd, "Use --name to specify the environment name")
	}
	if !environmentInteractive(o.flagFormat) {
		if o.flagProjectUUID == "" && o.flagProjectID == "" && flagProjectConfigPath == "" {
			return o.usage(cmd, "Outside a terminal, specify the project with --project-id, --project-uuid or --project")
		}
		var missing []string
		for _, flag := range []struct {
			name string
			set  bool
		}{{"--option", o.flagOption != ""}, {"--name", o.flagName != ""}, {"--yes", o.flagYes}} {
			if !flag.set {
				missing = append(missing, flag.name)
			}
		}
		if len(missing) > 0 {
			list := missing[len(missing)-1]
			if len(missing) > 1 {
				list = strings.Join(missing[:len(missing)-1], ", ") + " and " + list
			}
			return o.usage(cmd, "Outside a terminal, also specify "+list)
		}
	}
	return nil
}

// Run verifies the selected option before submitting a single creation request.
func (o *createEnvironmentOpts) Run(cmd *cobra.Command) error {
	defer environmentOutputMode(o.flagFormat)()
	defer tui.SetInteractiveMode(tui.IsInteractiveMode())
	tui.SetInteractiveMode(environmentInteractive(o.flagFormat))
	tokens, err := environmentLogin(cmd, o.flagFormat)
	if err != nil {
		return err
	}
	client := portalapi.NewClient(tokens)
	live, err := resolveLiveTarget(cmd.Context(), client, o.flagProjectUUID, o.flagProjectID, "")
	if err != nil {
		return reportEnvironmentError(cmd, o.flagFormat, err)
	}
	project := live.Project
	target := creationTarget{UUID: project.ProjectUuid.String(), ID: project.ProjectId, Name: live.ProjectName}
	// The portal decides whether free is offered. Naming it never authorizes a claim.
	optionValue := o.flagOption
	// Without an offer, "free" must never fall through to another option.
	if project.FreeOption == nil && strings.EqualFold(strings.TrimSpace(optionValue), freeOptionLabel) {
		return reportCreationError(cmd, o.flagFormat, target, unavailableEnvironmentOption(optionValue))
	}
	if free := project.FreeOption; free != nil {
		freeID := environmentValue(free.OptionId)
		if strings.EqualFold(optionValue, freeOptionLabel) || (optionValue != "" && optionValue == freeID) {
			if failure := freeOfferFailure(project); failure != nil {
				return reportFreeClaimFailure(cmd, o.flagFormat, client, *failure)
			}
			optionValue = freeID
		}
	}
	option, name, err := chooseEnvironmentCreation(project, target.Name, optionValue, o.flagName, o.flagYes, tui.IsInteractiveMode())
	if err != nil {
		// Let the guided picker display every blocker before offering recovery.
		if optionValue == "" && project.FreeOption != nil && len(availableEnvironmentChoices(project).Options) == 0 {
			if failure := freeOfferFailure(project); failure != nil && failure.Details.WaitlistEligible {
				return reportFreeClaimFailure(cmd, o.flagFormat, client, *failure)
			}
		}
		return reportCreationError(cmd, o.flagFormat, target, err)
	}
	if err := cmd.Context().Err(); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), 90*time.Second)
	defer cancel()
	receipt, err := client.CreateProjectEnvironment(ctx, target.UUID, portalapi.CreateProjectEnvironmentJSONRequestBody{Name: name, OptionId: option.OptionID})
	if errors.Is(err, portalapi.ErrEnvironmentCreationUncertain) {
		return reconcileEnvironmentCreation(cmd, o.flagFormat, client, target, name, err)
	}
	if err != nil {
		if option.Family == freeOptionLabel {
			if failure := freeClaimRefusal(err, target.UUID); failure != nil {
				return reportFreeClaimFailure(cmd, o.flagFormat, client, *failure)
			}
		}
		return reportCreationError(cmd, o.flagFormat, target, err)
	}
	return writeCreationReceipt(cmd, o.flagFormat, target, receipt)
}

// A creationTarget names the project for each audience: the UUID for
// requests, the ID for commands and the display name for people.
type creationTarget struct{ UUID, ID, Name string }

func (t creationTarget) listCommand(flags string) string {
	return strings.TrimSpace("metaplay get env "+flags) + " --project-id " + t.ID
}

type environmentReceipt struct {
	ProjectUUID     string `json:"projectUuid"`
	EnvironmentUUID string `json:"environmentUuid"`
	EnvironmentID   string `json:"environmentId"`
	Name            string `json:"name"`
	Status          string `json:"status"`
	PortalURL       string `json:"portalUrl"`
	InspectCommand  string `json:"inspectCommand"`
	SyncCommand     string `json:"syncCommand"`
}

func writeCreationReceipt(cmd *cobra.Command, format string, target creationTarget, receipt *portalapi.CreateProjectEnvironmentResponse) error {
	out := environmentReceipt{
		ProjectUUID: target.UUID, EnvironmentUUID: receipt.EnvironmentUuid.String(), EnvironmentID: receipt.EnvironmentId,
		Name: receipt.Name, Status: string(receipt.Status), PortalURL: receipt.PortalUrl,
		InspectCommand: "metaplay get env " + receipt.EnvironmentUuid.String(),
		SyncCommand:    "metaplay update project-environments",
	}
	if format == "json" {
		return writeEnvironmentJSON(cmd.OutOrStdout(), out)
	}
	var b strings.Builder
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, styles.RenderSuccess("✓ Environment provisioning started"))
	fmt.Fprintln(&b, "  This can take 10–15 minutes.")
	fmt.Fprintln(&b)
	writeEnvironmentFields(&b, [][2]string{
		{"Name", out.Name}, {"ID", out.EnvironmentID}, {"UUID", out.EnvironmentUUID},
		{"Project", nameWithID(target.Name, target.ID)}, {"Portal", out.PortalURL},
	})
	writeEnvironmentSection(&b, "Next steps")
	fmt.Fprintln(&b, "  Check progress with", styles.RenderPrompt(inspectEnvironmentCommand(out.EnvironmentID, target.ID, out.EnvironmentUUID)))
	fmt.Fprintln(&b, "  Once it is ready, run", styles.RenderPrompt(out.SyncCommand), "in the project directory.")
	fmt.Fprintln(&b)
	_, err := io.WriteString(cmd.OutOrStdout(), b.String())
	return err
}

// A matching name is a lead for inspection. Only the original receipt can
// attribute an environment to this request.
func reconcileEnvironmentCreation(cmd *cobra.Command, format string, client *portalapi.Client, target creationTarget, name string, cause error) error {
	// Interrupting the local request cannot cancel work already accepted by the portal.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(cmd.Context()), 15*time.Second)
	defer cancel()
	status, err := client.ReconcileProjectEnvironmentStatus(ctx, target.UUID)
	candidates := []string{}
	var labels []string
	reconciled := err == nil
	if reconciled {
		for _, env := range status.Environments {
			if environmentNameMatches(name, env.Name) {
				candidates = append(candidates, env.EnvironmentUuid.String())
				labels = append(labels, "Possible match: "+nameWithID(env.Name, env.EnvironmentId))
			}
		}
	}
	failure := environmentFailure{Code: "CREATION_UNCERTAIN", Message: "The portal did not confirm that provisioning started. The environment may or may not exist.",
		Details:  &environmentFailureDetails{ProjectUUID: target.UUID, Reconciled: &reconciled, Candidates: &candidates},
		NextStep: "Do not run the command again yet: it could create a second environment. First check '" + target.listCommand("") + "' or the portal.", labels: labels}
	if api, ok := errors.AsType[*portalapi.CLIAPIError](cause); ok {
		if api.SupportUrl != nil {
			failure.SupportURL = safeEnvironmentSupportURL(*api.SupportUrl)
		}
		if api.Code == "FREE_PROVISIONING_UNCERTAIN" {
			failure.NextStep = "Your free quota stays in use until this is resolved. " + failure.NextStep
		}
	}
	if !reconciled {
		failure.Message = "The portal did not confirm that provisioning started, and the project could not be read to check."
	}
	result := writeEnvironmentFailure(cmd, format, failure, false)
	if cmd.Context().Err() != nil && format != "json" {
		// The root interrupt handler suppresses ordinary command errors.
		displayError(result)
	}
	return result
}

func reportCreationError(cmd *cobra.Command, format string, target creationTarget, err error) error {
	// An interrupt in a dialog is not a failed creation. Let the caller end as interrupted.
	if errors.Is(err, context.Canceled) {
		return err
	}
	if clierrors.IsUsageError(err) {
		return reportEnvironmentError(cmd, format, err)
	}
	failure := environmentFailure{
		Code: "CREATION_FAILED", Message: "Could not create the environment.",
		NextStep: "List the options with '" + target.listCommand("--available") + "'.",
		Details:  &environmentFailureDetails{ProjectUUID: target.UUID},
	}
	if selection, ok := errors.AsType[*environmentSelectionError](err); ok {
		// Declining a prompt is not a failure, as elsewhere in the CLI.
		if selection.Code == "CANCELLED" && format != "json" {
			_, err := fmt.Fprintln(cmd.ErrOrStderr(), "\n"+styles.RenderMuted("Canceled. No environment was created."))
			return err
		}
		failure.Code, failure.Message, failure.labels = selection.Code, selection.Message, selection.Labels
		failure.Details.Choices = selection.Choices
		failure.NextStep = cmp.Or(selection.NextStep, failure.NextStep)
	} else if api, ok := errors.AsType[*portalapi.CLIAPIError](err); ok {
		failure.Code = api.Code
		failure.Details.Status = api.HTTPError.StatusCode
		if api.SupportUrl != nil {
			failure.SupportURL = safeEnvironmentSupportURL(*api.SupportUrl)
		}
	}
	switch failure.Code {
	case "CREATION_OPTION_UNAVAILABLE":
		failure.Code = "OPTION_UNAVAILABLE"
		failure.Message = "The selected option is no longer available."
	case "ENVIRONMENT_NAME_TAKEN":
		// The local check names the existing environment. The portal's refusal does not.
		failure.Code = "NAME_CONFLICT"
		failure.Message = "An environment with the same or an equivalent name already exists."
		fallthrough
	case "NAME_CONFLICT":
		failure.NextStep = "List the names in use with '" + target.listCommand("") + "' and choose another."
	case "INVALID_NAME":
		failure.Message = invalidEnvironmentNameMessage
		failure.NextStep = "Choose another name."
	case "INVALID_REQUEST":
		failure.Message = "The portal rejected the request as invalid."
		failure.NextStep = "Run 'metaplay create env --help' for usage details."
	case "PROJECT_ADMIN_REQUIRED", "FORBIDDEN":
		failure.Message = "Your account cannot create environments in this project."
		failure.NextStep = "Ask a project administrator for access."
	case "PROJECT_NOT_FOUND":
		failure.Message = "The project was not found, or your account cannot access it."
		failure.NextStep = "Check your projects with 'metaplay get projects'."
	case "UNAUTHORIZED":
		failure.Message = "Login required."
		failure.NextStep = "Run 'metaplay auth login' and try again."
	case "AGREEMENT_REQUIRED":
		failure.Message = "Required agreements have not been accepted."
		failure.NextStep = "Review and accept them in the portal, then try again."
	case "CANCELLED":
		failure.NextStep = "No environment was created."
	case "PROVISIONING_UNAVAILABLE":
		failure.Message = "Environments cannot be provisioned right now."
		failure.NextStep = "Check the project in the portal and try again later."
	}
	return writeEnvironmentFailure(cmd, format, failure, false)
}
