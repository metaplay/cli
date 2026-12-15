/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/common"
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
		Short:  "Check, join or leave the waitlist for a free environment",
		Hidden: true,
		Long: renderLong(&o, `
    The waitlist is for accounts that may create a free environment while all
    shared free capacity is in use. It belongs to your account, not to a
    project.

    Without flags, show whether you are on the waitlist. --join adds you and
    needs a project, because the project determines whether you are eligible.
    --leave removes you. Joining never creates an environment.
  `),
		Example: renderExample(`
    # Show whether you are on the waitlist.
    metaplay update free-env-waitlist

    # Join, with a project you would create the free environment in.
    metaplay update free-env-waitlist --join --project-id blue-game

    # Leave.
    metaplay update free-env-waitlist --leave
  `),
		Run: runCommand(&o),
	}
	o.register(cmd)
	cmd.Flags().BoolVar(&o.flagJoin, "join", false, "Join the waitlist. Needs a project, which determines eligibility")
	cmd.Flags().BoolVar(&o.flagLeave, "leave", false, "Leave the waitlist")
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
		return usage("Use --join or --leave alone, or neither to see whether you are on the waitlist")
	}
	selectors := 0
	for _, value := range []string{o.flagProjectUUID, o.flagProjectID, flagProjectConfigPath} {
		if value != "" {
			selectors++
		}
	}
	if !o.flagJoin && selectors != 0 {
		return usage("A project applies only to --join")
	}
	if o.flagJoin && selectors != 1 {
		return usage("With --join, specify one project with --project-id, --project-uuid or --project")
	}
	if flagProjectConfigPath != "" {
		defer environmentOutputMode(o.flagFormat)()
		checkout, err := readEnvironmentCheckout()
		if err != nil || checkout == nil || metaproj.ValidateProjectID(checkout.ProjectID) != nil {
			return usage("Specify a project directory whose metaplay-project.yaml has a valid projectID")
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
	action := "status"
	switch {
	case o.flagJoin:
		id := o.flagProjectUUID
		if o.flagProjectID != "" {
			project, err := chooseOrgAndProject(client, o.flagProjectID)
			if err != nil {
				return reportEnvironmentError(cmd, o.flagFormat, err)
			}
			if !portalapi.IsValidUUID(project.UUID) {
				return writeEnvironmentFailure(cmd, o.flagFormat, environmentFailure{Code: "MISSING_PROJECT_UUID", Message: "The portal did not return a valid project UUID.", NextStep: "Specify --project-uuid when joining."}, false)
			}
			id = project.UUID
		}
		action = "join"
		signup, joinErr := client.JoinFreeEnvironmentWaitlist(ctx, id)
		err = joinErr
		if err == nil {
			signedUpAt = &signup.SignedUpAt
		}
	case o.flagLeave:
		action = "leave"
		_, err = client.LeaveFreeEnvironmentWaitlist(ctx)
	default:
		status, getErr := client.GetFreeEnvironmentWaitlist(ctx)
		err = getErr
		if err == nil {
			signedUpAt = status.SignedUpAt
		}
	}
	if err != nil {
		return writeEnvironmentFailure(cmd, o.flagFormat, waitlistFailure(err, action), false)
	}
	message := "You are not on the free environment waitlist."
	leaveCommand := ""
	if signedUpAt != nil {
		leaveCommand = waitlistCommand + " --leave"
		message = "You are on the free environment waitlist, since " + environmentTimeText(*signedUpAt) + "."
		if o.flagJoin {
			message = "You joined the free environment waitlist. No environment was created."
		}
	} else if o.flagLeave {
		// The portal answers the same whether or not the account was on the list.
		message = "You are no longer on the free environment waitlist."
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
	_, err = fmt.Fprintln(cmd.OutOrStdout(), "\n"+message+"\n")
	return err
}

// waitlistFailure explains why reading the status, joining or leaving failed.
func waitlistFailure(err error, action string) environmentFailure {
	status := "'" + waitlistCommand + "'"
	failure := environmentFailure{Code: "PORTAL_ERROR", NextStep: "See whether you are on the waitlist with " + status + " before trying again."}
	switch action {
	case "join":
		failure.Message = "Could not join the free environment waitlist."
	case "leave":
		failure.Message = "Could not leave the free environment waitlist."
	default:
		failure.Message = "Could not read whether you are on the free environment waitlist."
		failure.NextStep = "Check your connection and try again."
	}
	api, ok := errors.AsType[*portalapi.CLIAPIError](err)
	if !ok {
		return failure
	}
	if api.SupportUrl != nil {
		failure.SupportURL = safeEnvironmentSupportURL(*api.SupportUrl)
	}
	failure.Code = api.Code
	failure.Details = &environmentFailureDetails{Status: api.HTTPError.StatusCode}
	available := "List the project's options with 'metaplay get env --available'."
	switch api.Code {
	case "ACCOUNT_CONFLICT":
		failure.Message = "The portal could not match your account."
		failure.NextStep = "Sign in again with 'metaplay auth login', or contact support."
	case "INVALID_REQUEST":
		failure.Message = "The portal did not accept the request."
		failure.NextStep = "Run '" + waitlistCommand + " --help' for usage details."
	case "INTERNAL_ERROR":
		failure.NextStep = "Try again later. Contact support if this continues."
	case "FREE_CAPACITY_AVAILABLE":
		failure.Message = "Free capacity is available again, so there is nothing to wait for."
		failure.NextStep = "Create the environment with 'metaplay create env --option free'."
	case "FREE_AVAILABILITY_CHANGED":
		failure.Message = "Free availability changed while joining."
		failure.NextStep = available
	case "CREATION_OPTION_UNAVAILABLE":
		failure.Message = "The waitlist is not open for this project."
		failure.NextStep = available
	case "FREE_USER_QUOTA":
		failure.Message = "You are at your limit of free environments, so the waitlist does not apply."
		failure.NextStep = "To create another, delete one in the portal first."
	case "FREE_ORGANIZATION_ROLE_REQUIRED":
		failure.Message = "Only an organization owner or administrator can join the waitlist."
		failure.NextStep = "Ask an organization owner to join or to change your role."
	case "FREE_VERIFICATION_REQUIRED":
		failure.Message = "The waitlist needs a verified email address."
		failure.NextStep = "Verify your email at " + strings.TrimRight(common.PortalBaseURL, "/") + "/user."
	case "FORBIDDEN", "PROJECT_NOT_FOUND":
		failure.Message = "The project was not found, or your account cannot access it."
		failure.NextStep = "Check your projects with 'metaplay get projects'."
	case "AGREEMENT_REQUIRED":
		failure.Message = "Required agreements have not been accepted."
		failure.NextStep = "Review and accept them in the portal, then try again."
	case "UNAUTHORIZED":
		failure.Message = "Login required."
		failure.NextStep = "Run 'metaplay auth login' and try again."
	case "FREE_TEMPORARILY_UNAVAILABLE", "SERVICE_UNAVAILABLE":
		failure.Message = "The free environment waitlist is temporarily unavailable."
		failure.NextStep = "Try again later. First see whether you are on the waitlist with " + status + "."
	}
	return failure
}
