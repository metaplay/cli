/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
)

type deleteEnvironmentOpts struct {
	environmentCommandFlags
	argTarget string
	flagYes   bool
}

func init() {
	group := &cobra.Command{Use: "delete", Short: "Delete cloud resources", GroupID: "manage", Hidden: true}
	rootCmd.AddCommand(group)
	o := deleteEnvironmentOpts{}
	cmd := &cobra.Command{
		Use: "environment TARGET", Aliases: []string{"env"}, Hidden: true,
		Short: "Permanently delete a managed free environment",
		Long: renderLong(&o, `
    Permanently delete a managed free environment and all its data.
    Specify an environment UUID or full ID. Within a project you can also
    use a short ID, display name or alias from metaplay-project.yaml.

    In a terminal, type the full environment ID to confirm. Outside a
    terminal and with --format=json, supply --yes. Use the UUID in scripts
    so a repeated command cannot delete a replacement with the same name.

    The command returns when the portal accepts the request. The environment
    continues to count toward your quota until the portal confirms release.
    Check progress with 'metaplay get env UUID'.
  `),
		Run: runCommand(&o),
	}
	o.register(cmd)
	cmd.Flags().BoolVar(&o.flagYes, "yes", false, "Confirm permanent deletion in non-interactive mode")
	group.AddCommand(cmd)
}

func (o *deleteEnvironmentOpts) Prepare(cmd *cobra.Command, args []string) error {
	if err := o.validate(cmd); err != nil {
		return err
	}
	if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
		return o.usage(cmd, "Specify exactly one environment target")
	}
	if !environmentInteractive(o.flagFormat) && !o.flagYes {
		return o.usage(cmd, "Outside a terminal or with --format=json, specify --yes to confirm permanent deletion")
	}
	o.argTarget = args[0]
	return nil
}

func (o *deleteEnvironmentOpts) Run(cmd *cobra.Command) error {
	defer environmentOutputMode(o.flagFormat)()
	defer tui.SetInteractiveMode(tui.IsInteractiveMode())
	tui.SetInteractiveMode(environmentInteractive(o.flagFormat))
	tokens, err := environmentLogin(cmd, o.flagFormat)
	if err != nil {
		return err
	}
	client := portalapi.NewClient(tokens)
	live, err := resolveEnvironmentTarget(cmd.Context(), client, o.flagProjectUUID, o.flagProjectID, o.argTarget, true)
	if err != nil {
		if api, ok := errors.AsType[*portalapi.CLIAPIError](err); ok && api.Code == "ENVIRONMENT_NOT_FOUND" {
			return writeEnvironmentFailure(cmd, o.flagFormat, environmentFailure{
				Code: api.Code, Message: environmentNoLongerVisible,
				Details:  &environmentFailureDetails{Status: api.HTTPError.StatusCode},
				NextStep: "Verify the UUID and your access with the project owner. Do not retry by name.",
			}, false)
		}
		return reportEnvironmentError(cmd, o.flagFormat, err)
	}
	env := live.Environment
	uuid := env.EnvironmentUuid.String()
	if code := deletionBlocker(env); code != "" {
		return writeDeletionFailure(cmd, o.flagFormat, deletionFailure(env, code))
	}
	if environmentValue(env.FreeState) == "released" {
		return writeDeletionReceipt(cmd, o.flagFormat, env, "released", "released", nil)
	}
	if teardown := environmentValue(env.FreeTeardown); teardown != "" && teardown != "retryable" && !canConfirmRelease(env) {
		return writeDeletionReceipt(cmd, o.flagFormat, env, "pending", teardown, nil)
	}
	if tui.IsInteractiveMode() {
		confirmed, err := confirmEnvironmentDeletion(cmd, client, env)
		if err != nil {
			return reportEnvironmentError(cmd, o.flagFormat, err)
		}
		if err := cmd.Context().Err(); err != nil {
			return err
		}
		if !confirmed {
			_, err := fmt.Fprintln(cmd.ErrOrStderr(), "Deletion canceled. No request was sent.")
			return err
		}
	}
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), 90*time.Second)
	defer cancel()
	receipt, err := client.DeleteEnvironment(ctx, uuid)
	if err == nil && receipt.EnvironmentId == env.EnvironmentId {
		return writeDeletionReceipt(cmd, o.flagFormat, env, string(receipt.Status), string(receipt.State), receipt.ReleasedAt)
	}
	// A different human ID is as uncertain as a missing receipt.
	failure := deletionFailure(env, "DELETION_UNCERTAIN")
	if api, ok := errors.AsType[*portalapi.CLIAPIError](err); ok && !errors.Is(err, portalapi.ErrEnvironmentDeletionUncertain) {
		failure = deletionFailure(env, api.Code)
		failure.Details = &environmentFailureDetails{Status: api.HTTPError.StatusCode}
	}
	result := writeDeletionFailure(cmd, o.flagFormat, failure)
	if cmd.Context().Err() != nil && o.flagFormat != "json" {
		displayError(result)
	}
	return result
}

const removalRetryWarning = "If infrastructure is ready, the portal may request removal again."

// Both requests check for absence. Only a retry can send another removal.
func canConfirmRelease(env *portalapi.GetEnvironmentResponse) bool {
	return environmentValue(env.FreeState) == "tearing_down" &&
		(environmentValue(env.FreeTeardown) == "acknowledged" || environmentValue(env.FreeTeardown) == "retryable") &&
		env.Lifecycle == "pending-removal" && env.Infrastructure.Status == "not-provisioned"
}

// The offer to create another environment says nothing about an existing
// allocation. Check the live allocation and readiness before asking for consent.
func deletionBlocker(env *portalapi.GetEnvironmentResponse) string {
	const unknown = "ENVIRONMENT_READINESS_UNKNOWN"
	const support = "ENVIRONMENT_REMOVAL_REQUIRES_SUPPORT"
	const provisioning = "ENVIRONMENT_PROVISIONING"
	// The allocation can be visible even when the environment profile is absent.
	if (env.Family != nil && *env.Family != freeOptionLabel) || env.HostingType != string(portalapi.HostingTypeMetaplayHosted) {
		return support
	}
	if metaproj.ValidateEnvironmentID(portalapi.HostingTypeMetaplayHosted, env.EnvironmentId) != nil || strings.TrimSpace(env.Name) == "" {
		return unknown
	}
	state, teardown := environmentValue(env.FreeState), environmentValue(env.FreeTeardown)
	switch state {
	case "tearing_down":
		switch teardown {
		case "sending", "acknowledged":
			return ""
		case "support_required", "awaiting_stack_report":
			return support
		case "retryable":
			if canConfirmRelease(env) {
				return ""
			}
			if env.Lifecycle != "pending-removal" {
				return unknown
			}
		default:
			return unknown
		}
	case "released":
		if teardown != "" {
			return unknown
		}
		return ""
	case "provisioning":
		return provisioning
	case "running", "sleeping":
		if teardown != "" || env.Lifecycle != "active" {
			return unknown
		}
	default:
		return unknown
	}
	switch env.Infrastructure.Status {
	case "creating":
		return provisioning
	case "destroying", "failed", "destroying-failed":
		return support
	case "ready":
		return ""
	default:
		return unknown
	}
}

func confirmEnvironmentDeletion(cmd *cobra.Command, client *portalapi.Client, env *portalapi.GetEnvironmentResponse) (bool, error) {
	orgs, err := fetchAccessibleOrganizations(client)
	if err != nil {
		return false, err
	}
	for _, org := range orgs {
		for _, project := range org.Projects {
			if project.UUID != env.ProjectUuid.String() || (env.ProjectId != nil && project.HumanID != *env.ProjectId) {
				continue
			}
			var b strings.Builder
			writeEnvironmentSection(&b, "Delete environment")
			writeEnvironmentFields(&b, [][2]string{
				{"Organization", org.Name}, {"Project", nameWithID(project.Name, project.HumanID)},
				{"Name", env.Name}, {"ID", env.EnvironmentId}, {"UUID", env.EnvironmentUuid.String()}, {"Family", freeOptionLabel},
			})
			if canConfirmRelease(env) {
				fmt.Fprintln(&b, "The stack reports no infrastructure. The portal will check whether it can release the allocation.")
			}
			if environmentValue(env.FreeTeardown) == "retryable" {
				fmt.Fprintln(&b, removalRetryWarning)
			}
			fmt.Fprintln(&b, styles.RenderError("This permanently deletes the environment and all its data. This cannot be undone."))
			fmt.Fprintf(&b, "Type %s to confirm deletion: ", env.EnvironmentId)
			if _, err := io.WriteString(cmd.ErrOrStderr(), b.String()); err != nil {
				return false, err
			}
			return readEnvironmentAnswer(cmd.Context(), cmd.InOrStdin()) == env.EnvironmentId, nil
		}
	}
	return false, &environmentSelectionError{Code: "project_mismatch", Message: "Could not verify the environment's organization and project."}
}

const environmentNoLongerVisible = "The environment is no longer visible. Release is unconfirmed."

func deletionFailure(env *portalapi.GetEnvironmentResponse, code string) environmentFailure {
	uuid := env.EnvironmentUuid.String()
	inspect := "Check 'metaplay get env " + uuid + "'"
	failure := environmentFailure{Code: code}
	switch code {
	case "ENVIRONMENT_REMOVAL_REQUIRES_SUPPORT":
		failure.Message = "This environment requires manual removal."
		failure.NextStep = "Contact project support to remove the environment."
		if family := environmentValue(env.Family); family != "" && family != freeOptionLabel && family != "unknown" && env.FreeState == nil {
			failure.Message = "Only free environments can be deleted from the CLI."
			failure.NextStep = "To remove this environment, contact project support."
		}
		failure.SupportURL = strings.TrimRight(common.PortalBaseURL, "/") + "/projects/" + env.ProjectUuid.String() + "?tab=2"
	case "ENVIRONMENT_PROVISIONING":
		failure.Message = "The environment is still provisioning."
		failure.NextStep = inspect + " after provisioning finishes."
	case "ENVIRONMENT_READINESS_UNKNOWN":
		failure.Message = "Could not verify that the environment can be safely deleted."
		failure.NextStep = inspect + " later or contact project support."
	case "ENVIRONMENT_REMOVAL_RETRYABLE":
		failure.Message = "The portal did not acknowledge removal. Release is unconfirmed."
		failure.NextStep = inspect + ". To retry, confirm deletion again with 'metaplay delete env " + uuid + "'."
	case "DELETION_UNCERTAIN":
		failure.Message = "Deletion may have started. The portal did not confirm the outcome."
		failure.NextStep = inspect + " before retrying. Do not retry automatically."
	case "ENVIRONMENT_NOT_FOUND":
		failure.Message = environmentNoLongerVisible
		failure.NextStep = inspect + " and verify your access with the project owner. Do not retry by name."
	case "FORBIDDEN":
		failure.Message = "You do not have permission to delete this environment."
		failure.NextStep = inspect + " and ask an organization owner or administrator to remove it."
	case "UNAUTHORIZED":
		failure.Message = "Login required."
		failure.NextStep = "Run 'metaplay auth login'."
	case "ACCOUNT_CONFLICT":
		failure.Message = "The portal reported an account conflict."
		failure.NextStep = "Check your account with 'metaplay auth whoami' and contact support if the conflict persists."
	case "INVALID_REQUEST":
		failure.Message = "The portal rejected the deletion request as invalid."
		failure.NextStep = inspect + " and verify that the UUID identifies the intended environment."
	default:
		failure.Message = "The portal refused the deletion request."
		failure.NextStep = inspect + " and verify your access in the portal."
	}
	return failure
}

func writeDeletionFailure(cmd *cobra.Command, format string, failure environmentFailure) error {
	if format != "json" && failure.SupportURL != "" {
		failure.NextStep += "\n  " + failure.SupportURL
		failure.SupportURL = ""
	}
	return writeEnvironmentFailure(cmd, format, failure, false)
}

func writeDeletionReceipt(cmd *cobra.Command, format string, env *portalapi.GetEnvironmentResponse, status, state string, releasedAt *string) error {
	uuid := env.EnvironmentUuid.String()
	out := struct {
		environmentReceipt
		State      string  `json:"state"`
		ReleasedAt *string `json:"releasedAt"`
		NextStep   string  `json:"nextStep"`
	}{
		environmentReceipt: environmentReceipt{
			ProjectUUID: env.ProjectUuid.String(), EnvironmentUUID: uuid, EnvironmentID: env.EnvironmentId,
			Name: env.Name, PortalURL: env.PortalUrl, Status: status,
			InspectCommand: "metaplay get env " + uuid, SyncCommand: "metaplay update project-environments",
		},
		State: state, ReleasedAt: releasedAt,
	}
	if format != "json" {
		message := "Deletion requested. The free slot is still in use."
		hint, command := "Check progress with", out.InspectCommand
		switch {
		case state == "released":
			message = "Environment deleted. The free slot has been released."
			hint, command = "In your project directory, run", out.SyncCommand
		case status == "pending":
			message = "Deletion is already in progress. The free slot is still in use."
		}
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "\n%s\n  %s %s\n\n", styles.RenderSuccess(message), hint, styles.RenderPrompt(command))
		return err
	}
	var steps []string
	if state == "released" {
		steps = []string{"Run '" + out.SyncCommand + "' in the project directory to refresh the local environment list."}
	} else {
		quota := "metaplay get env --available --project-uuid " + out.ProjectUUID
		if id := environmentValue(env.ProjectId); metaproj.ValidateProjectID(id) == nil {
			quota = "metaplay get env --available --project-id " + id
		}
		steps = []string{
			"The environment still counts toward your quota until release.",
			"Check progress with '" + out.InspectCommand + "'.",
			"If free environments are still offered, check availability with '" + quota + "'.",
			"After release, run '" + out.SyncCommand + "' in the project directory.",
		}
	}
	out.NextStep = strings.Join(steps, " ")
	return writeEnvironmentJSON(cmd.OutOrStdout(), out)
}
