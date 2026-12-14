/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"errors"
	"fmt"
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
	flagOptionID, flagName string
	flagYes, flagFree      bool
}

func init() {
	create := &cobra.Command{Use: "create", Short: "Create cloud resources"}
	rootCmd.AddCommand(create)
	o := createEnvironmentOpts{}
	cmd := &cobra.Command{
		Use: "environment", Aliases: []string{"env"},
		Short: "Create a cloud environment from existing capacity",
		Long: renderLong(&o, `
    Choose a project, an available option and a display name.
    Run 'metaplay get env --available' to find option IDs.
    In scripts, specify a project, --option-id, --name and --yes.
    JSON mode never prompts. Acceptance starts provisioning and leaves
    your local project untouched.
  `),
		Example: renderExample(`
    metaplay create env --project-id blue-game
    metaplay create env --project-uuid "$PROJECT_UUID" --option-id "$OPTION_ID" --name "QA East" --yes --format=json
  `),
		Run: runCommand(&o),
	}
	o.register(cmd)
	flags := cmd.Flags()
	flags.Func("option-id", "Exact option `ID` from get env --available", environmentSelector(&o.flagOptionID))
	flags.Func("name", "Environment display `name`", func(value string) error {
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
	flags.BoolVar(&o.flagYes, "yes", false, "Confirm creation without prompting")
	flags.BoolVar(&o.flagFree, "free", false, "Select the advertised Free option")
	flags.Lookup("free").Hidden = true
	create.AddCommand(cmd)
}

func (o *createEnvironmentOpts) interactive() bool {
	return o.flagFormat != "json" && tui.IsInteractiveTerminal(os.Stdin) && tui.IsInteractiveTerminal(os.Stderr)
}

// Prepare requires explicit consent and a complete selection for unattended use.
func (o *createEnvironmentOpts) Prepare(cmd *cobra.Command, args []string) error {
	if err := o.validate(cmd); err != nil {
		return err
	}
	usage := func(message string) error {
		return reportEnvironmentError(cmd, o.flagFormat, clierrors.NewUsageError(message))
	}
	if len(args) != 0 {
		return usage("Use --name to specify the environment name")
	}
	if o.flagFree && o.flagOptionID != "" {
		return usage("Specify only one creation option")
	}
	if !o.interactive() {
		if o.flagProjectUUID == "" && o.flagProjectID == "" && flagProjectConfigPath == "" {
			return usage("Specify --project-uuid, --project-id or --project for unattended creation")
		}
		if o.flagFree && (o.flagName == "" || !o.flagYes) {
			return usage("Specify --name and --yes for unattended creation")
		}
		if (o.flagOptionID == "" && !o.flagFree) || o.flagName == "" || !o.flagYes {
			return usage("Specify --option-id, --name and --yes for unattended creation")
		}
	}
	return nil
}

// Run verifies the selected option before submitting a single creation request.
func (o *createEnvironmentOpts) Run(cmd *cobra.Command) error {
	defer environmentOutputMode(o.flagFormat)()
	defer tui.SetInteractiveMode(tui.IsInteractiveMode())
	tui.SetInteractiveMode(o.interactive())
	tokens, err := environmentLogin(cmd, o.flagFormat)
	if err != nil {
		return err
	}
	client := portalapi.NewClient(tokens)
	project, _, err := resolveLiveEnvironment(cmd.Context(), client, o.flagProjectUUID, o.flagProjectID, "")
	if err != nil {
		return reportEnvironmentError(cmd, o.flagFormat, err)
	}
	id := project.ProjectUuid.String()
	optionID := o.flagOptionID
	if o.flagFree && project.FreeOption == nil {
		return reportCreationError(cmd, o.flagFormat, id, &environmentSelectionError{Code: "OPTION_UNAVAILABLE", Message: "The requested option is unavailable."})
	}
	if free := project.FreeOption; free != nil {
		freeID := environmentValue(free.OptionId)
		if o.flagFree || (optionID != "" && optionID == freeID) {
			if failure := freeOfferFailure(project); failure != nil {
				return writeEnvironmentFailure(cmd, o.flagFormat, *failure, false)
			}
			optionID = freeID
		}
	}
	option, name, err := chooseEnvironmentCreation(project, optionID, o.flagName, o.flagYes, tui.IsInteractiveMode())
	if err != nil {
		return reportCreationError(cmd, o.flagFormat, id, err)
	}
	if err := cmd.Context().Err(); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), 90*time.Second)
	defer cancel()
	receipt, err := client.CreateProjectEnvironment(ctx, id, portalapi.CreateProjectEnvironmentJSONRequestBody{Name: name, OptionId: option.OptionID})
	if errors.Is(err, portalapi.ErrEnvironmentCreationUncertain) {
		return reconcileEnvironmentCreation(cmd, o.flagFormat, client, id, name, err)
	}
	if err != nil {
		if option.Family == "free" {
			if failure := freeClaimRefusal(err, id); failure != nil {
				return writeEnvironmentFailure(cmd, o.flagFormat, *failure, false)
			}
		}
		return reportCreationError(cmd, o.flagFormat, id, err)
	}
	return writeCreationReceipt(cmd, o.flagFormat, id, receipt)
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

func writeCreationReceipt(cmd *cobra.Command, format, id string, receipt *portalapi.CreateProjectEnvironmentResponse) error {
	out := environmentReceipt{
		ProjectUUID: id, EnvironmentUUID: receipt.EnvironmentUuid.String(), EnvironmentID: receipt.EnvironmentId,
		Name: receipt.Name, Status: string(receipt.Status), PortalURL: receipt.PortalUrl,
		InspectCommand: "metaplay get env " + receipt.EnvironmentUuid.String(),
		SyncCommand:    "metaplay update project-environments",
	}
	if format == "json" {
		return writeEnvironmentJSON(cmd.OutOrStdout(), out)
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s for %s (%s)\nProject UUID: %s\nEnvironment UUID: %s\n%s\nCheck progress with %s\nOnce ready, run %s in the project checkout.\n",
		styles.RenderSuccess("Creation accepted"), out.Name, out.EnvironmentID, id, out.EnvironmentUUID, out.PortalURL, styles.RenderPrompt(out.InspectCommand), styles.RenderPrompt(out.SyncCommand))
	return err
}

// A matching name is a lead for inspection. Only the original receipt can
// attribute an environment to this request.
func reconcileEnvironmentCreation(cmd *cobra.Command, format string, client *portalapi.Client, id, name string, cause error) error {
	// Interrupting the local request cannot cancel work already accepted by the Portal.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(cmd.Context()), 15*time.Second)
	defer cancel()
	status, err := client.ReconcileProjectEnvironmentStatus(ctx, id)
	candidates := []string{}
	reconciled := err == nil
	if reconciled {
		for _, env := range status.Environments {
			if environmentNameMatches(name, env.Name) {
				candidates = append(candidates, env.EnvironmentUuid.String())
			}
		}
	}
	failure := environmentFailure{Code: "CREATION_UNCERTAIN", Message: "The Portal did not confirm creation. A matching name cannot prove which request created an environment.",
		Details:  &environmentFailureDetails{ProjectUUID: id, Reconciled: &reconciled, Candidates: &candidates},
		NextStep: "Do not resubmit. Check metaplay get env --project-uuid " + id + " and confirm the outcome in the Portal."}
	if api, ok := errors.AsType[*portalapi.CLIAPIError](cause); ok {
		if api.SupportUrl != nil {
			failure.SupportURL = safeEnvironmentSupportURL(*api.SupportUrl)
		}
		if api.Code == "FREE_PROVISIONING_UNCERTAIN" {
			failure.NextStep = "Quota remains occupied. " + failure.NextStep
		}
	}
	if !reconciled {
		failure.Message = "Creation is unconfirmed and the follow-up project check failed."
	}
	result := writeEnvironmentFailure(cmd, format, failure, false)
	if cmd.Context().Err() != nil && format != "json" {
		// The root interrupt handler suppresses ordinary command errors.
		displayError(result)
	}
	return result
}

func reportCreationError(cmd *cobra.Command, format, id string, err error) error {
	if clierrors.IsUsageError(err) {
		return reportEnvironmentError(cmd, format, err)
	}
	refresh := "Run metaplay get env --available --project-uuid " + id + " and choose an available option."
	failure := environmentFailure{Code: "CREATION_FAILED", Message: "Could not create the environment.", NextStep: refresh, Details: &environmentFailureDetails{ProjectUUID: id}}
	if selection, ok := errors.AsType[*environmentSelectionError](err); ok {
		failure.Code, failure.Message = selection.Code, selection.Message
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
	case "ENVIRONMENT_NAME_TAKEN", "NAME_CONFLICT":
		failure.Code = "NAME_CONFLICT"
		failure.Message = "An environment with the same or an equivalent name already exists."
		failure.NextStep = "Check metaplay get env --project-uuid " + id + " and choose another name."
	case "INVALID_NAME", "INVALID_REQUEST":
		failure.NextStep = "Check the name and option ID with metaplay create env --help."
	case "PROJECT_ADMIN_REQUIRED", "FORBIDDEN":
		failure.NextStep = "Ask a project administrator for permission to create environments."
	case "PROJECT_NOT_FOUND":
		failure.NextStep = "Check project access with metaplay get projects."
	case "UNAUTHORIZED":
		failure.NextStep = "Run metaplay auth login."
	case "AGREEMENT_REQUIRED":
		failure.NextStep = "Review the required agreements in the Portal."
	case "CANCELLED":
		failure.NextStep = "No creation request was sent."
	case "PROVISIONING_UNAVAILABLE":
		failure.Message = "Provisioning is temporarily unavailable."
		failure.NextStep = "Check the project in the Portal and try again later."
	}
	return writeEnvironmentFailure(cmd, format, failure, false)
}
