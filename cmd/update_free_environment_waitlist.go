/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
)

const waitlistCommand = "metaplay update free-env-waitlist"

type updateFreeEnvironmentWaitlistOpts struct {
	environmentCommandFlags
	flagJoin, flagLeave bool
}

func init() {
	o := updateFreeEnvironmentWaitlistOpts{}
	cmd := &cobra.Command{
		Use:    "free-env-waitlist",
		Short:  "Check your Free environment waitlist membership, join or leave",
		Hidden: true,
		Run:    runCommand(&o),
	}
	o.register(cmd)
	cmd.Flags().BoolVar(&o.flagJoin, "join", false, "Join using the selected project's eligibility")
	cmd.Flags().BoolVar(&o.flagLeave, "leave", false, "Remove your signup")
	updateCmd.AddCommand(cmd)
}

// Prepare separates project-specific eligibility from account-wide membership.
func (o *updateFreeEnvironmentWaitlistOpts) Prepare(cmd *cobra.Command, args []string) error {
	if err := o.validate(cmd); err != nil {
		return err
	}
	usage := func(message string) error {
		return reportEnvironmentError(cmd, o.flagFormat, clierrors.NewUsageError(message))
	}
	if len(args) != 0 || (o.flagJoin && o.flagLeave) {
		return usage("Use --join or --leave alone, or omit both to check membership")
	}
	selectors := 0
	for _, value := range []string{o.flagProjectUUID, o.flagProjectID, flagProjectConfigPath} {
		if value != "" {
			selectors++
		}
	}
	if !o.flagJoin && selectors != 0 {
		return usage("Project selection applies only to --join")
	}
	if o.flagJoin && selectors != 1 {
		return usage("For --join specify exactly one of --project-uuid, --project-id or --project")
	}
	if flagProjectConfigPath != "" {
		defer environmentOutputMode(o.flagFormat)()
		checkout, err := readEnvironmentCheckout()
		if err != nil || checkout == nil || metaproj.ValidateProjectID(checkout.ProjectID) != nil {
			return usage("Specify a checkout with a valid projectID in metaplay-project.yaml")
		}
		o.flagProjectID = checkout.ProjectID
	}
	return nil
}

// Run performs only the requested membership operation.
func (o *updateFreeEnvironmentWaitlistOpts) Run(cmd *cobra.Command) error {
	defer environmentOutputMode(o.flagFormat)()
	tokens, err := environmentLogin(cmd, o.flagFormat)
	if err != nil {
		return err
	}
	client := portalapi.NewClient(tokens)
	ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
	defer cancel()
	var signedUpAt *string
	switch {
	case o.flagJoin:
		id := o.flagProjectUUID
		if o.flagProjectID != "" {
			project, err := chooseOrgAndProject(client, o.flagProjectID)
			if err != nil {
				return reportEnvironmentError(cmd, o.flagFormat, err)
			}
			if !portalapi.IsValidUUID(project.UUID) {
				return writeEnvironmentFailure(cmd, o.flagFormat, environmentFailure{Code: "MISSING_PROJECT_UUID", Message: "Portal did not return a valid project UUID.", NextStep: "Specify --project-uuid when joining."}, false)
			}
			id = project.UUID
		}
		signup, joinErr := client.JoinFreeEnvironmentWaitlist(ctx, id)
		err = joinErr
		if err == nil {
			signedUpAt = &signup.SignedUpAt
		}
	case o.flagLeave:
		_, err = client.LeaveFreeEnvironmentWaitlist(ctx)
	default:
		status, getErr := client.GetFreeEnvironmentWaitlist(ctx)
		err = getErr
		if err == nil {
			signedUpAt = status.SignedUpAt
		}
	}
	if err != nil {
		return writeEnvironmentFailure(cmd, o.flagFormat, waitlistFailure(err), false)
	}
	message := "You are not on the Free environment waitlist."
	leaveCommand := ""
	if signedUpAt != nil {
		leaveCommand = waitlistCommand + " --leave"
		message = "You are on the Free environment waitlist."
		if o.flagJoin {
			message = "You joined the Free environment waitlist. No environment was created."
		}
	} else if o.flagLeave {
		message = "You left the Free environment waitlist."
	}
	if o.flagFormat == "json" {
		return writeEnvironmentJSON(cmd.OutOrStdout(), struct {
			SignedUpAt   *string `json:"signedUpAt"`
			LeaveCommand string  `json:"leaveCommand,omitempty"`
		}{signedUpAt, leaveCommand})
	}
	if leaveCommand != "" {
		message += "\nTo leave, run " + styles.RenderPrompt(leaveCommand)
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), message)
	return err
}

func waitlistFailure(err error) environmentFailure {
	failure := environmentFailure{Code: "PORTAL_ERROR", Message: "Could not confirm your Free environment waitlist membership.", NextStep: "Check your membership with " + waitlistCommand + " before retrying."}
	api, ok := errors.AsType[*portalapi.CLIAPIError](err)
	if !ok {
		return failure
	}
	if api.SupportUrl != nil {
		failure.SupportURL = safeEnvironmentSupportURL(*api.SupportUrl)
	}
	failure.Code = api.Code
	failure.Details = &environmentFailureDetails{Status: api.HTTPError.StatusCode}
	switch api.Code {
	case "ACCOUNT_CONFLICT":
		failure.Message = "The Portal could not match your account."
		failure.NextStep = "Check the account with metaplay auth login or contact support."
	case "INVALID_REQUEST":
		failure.NextStep = "Check the arguments with " + waitlistCommand + " --help."
	case "INTERNAL_ERROR":
		failure.NextStep = "Try again later. Contact support if this continues."
	case "FREE_CAPACITY_AVAILABLE":
		failure.Message = "Free capacity is available again."
		failure.NextStep = "Run metaplay get env --available for the project and retry creation."
	case "FREE_AVAILABILITY_CHANGED":
		failure.Message = "Free availability changed during signup."
		failure.NextStep = "Check the project's current options with metaplay get env --available."
	case "CREATION_OPTION_UNAVAILABLE":
		failure.Message = "Free signup is unavailable for this project."
		failure.NextStep = "Check the project's current options with metaplay get env --available."
	case "FREE_USER_QUOTA":
		failure.Message = "You have reached your personal Free environment quota."
		failure.NextStep = "Inspect your existing Free environments in the Portal or contact support."
	case "FREE_ORGANIZATION_ROLE_REQUIRED":
		failure.Message = "Your organization role does not allow signup."
		failure.NextStep = "Ask an organization administrator to review your role."
	case "FREE_VERIFICATION_REQUIRED":
		failure.NextStep = "Complete account verification in the Portal."
	case "FORBIDDEN", "PROJECT_NOT_FOUND":
		failure.NextStep = "Check your account and project access in the Portal."
	case "AGREEMENT_REQUIRED":
		failure.NextStep = "Review the required agreements in the Portal."
	case "UNAUTHORIZED":
		failure.NextStep = "Run metaplay auth login and try again."
	case "FREE_TEMPORARILY_UNAVAILABLE", "SERVICE_UNAVAILABLE":
		failure.Message = "The Free environment waitlist is temporarily unavailable."
		failure.NextStep = "Try again later. Check your membership with " + waitlistCommand + " first."
	}
	return failure
}
