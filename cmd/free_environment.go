/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"errors"
	"slices"
	"strings"

	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/portalapi"
)

// An absent offer and an advertised option with a blocker require different
// guidance. Keep the shortcut out of discovery and never infer eligibility.
func freeCreationFailure(code string, quota *environmentQuotaOutput, eligible bool) environmentFailure {
	failure := environmentFailure{Code: code, Details: &environmentFailureDetails{}}
	if quota != nil && quota.Used > 0 {
		failure.Details.Quota = quota
	}
	switch code {
	case "FREE_USER_QUOTA":
		failure.Message = "Your Free quota is occupied across organizations."
		failure.Details.Quota = quota
		failure.NextStep = "Inspect the environments you can access or contact support. Sleeping environments and pending deletions still count."
	case "FREE_SHARED_CAPACITY":
		failure.Message = "Shared Free capacity is full."
		failure.NextStep = "Check availability again later."
		if eligible {
			failure.Details.WaitlistEligible = true
			failure.NextStep = "You can join the waitlist in the Portal or check availability later."
		}
	case "FREE_VERIFICATION_REQUIRED":
		failure.Message = "A verified email address is required."
		failure.NextStep = "Verify your email at " + strings.TrimRight(common.PortalBaseURL, "/") + "/user or switch accounts with metaplay auth login."
	case "FREE_ORGANIZATION_ROLE_REQUIRED":
		failure.Message = "Only an organization owner or administrator can claim a Free environment."
		failure.NextStep = "Ask an organization owner about access."
	case "FREE_PROVISIONING_REFUSED":
		failure.Message = "Provisioning was refused and the claim was released."
		failure.NextStep = "Check current availability before trying again."
	case "FREE_TEMPORARILY_UNAVAILABLE":
		failure.Message = "Free environments are temporarily unavailable."
		failure.NextStep = "Check availability later or contact support."
	default:
		failure.Code = "OPTION_UNAVAILABLE"
		failure.Message = "The requested option is unavailable."
		failure.NextStep = "Refresh the project's options with metaplay get env --available."
	}
	return failure
}

func freeOfferFailure(status *portalapi.GetProjectEnvironmentStatusResponse) *environmentFailure {
	free := status.FreeOption
	if free == nil {
		return nil
	}
	if len(free.Blockers) == 0 && status.CreateEnvironment.Available && free.AvailableCount > 0 && environmentValue(free.OptionId) != "" {
		return nil
	}
	// When several conditions apply, address account restrictions first.
	code := "FREE_TEMPORARILY_UNAVAILABLE"
	switch {
	case slices.Contains(free.Blockers, portalapi.OrganizationRoleRequired):
		code = "FREE_ORGANIZATION_ROLE_REQUIRED"
	case slices.Contains(free.Blockers, portalapi.VerifiedEmailRequired):
		code = "FREE_VERIFICATION_REQUIRED"
	case slices.Contains(free.Blockers, portalapi.UserQuota):
		code = "FREE_USER_QUOTA"
	case len(free.Blockers) == 1 && free.Blockers[0] == portalapi.SharedCapacity:
		code = "FREE_SHARED_CAPACITY"
	}
	failure := freeCreationFailure(code, freeOfferQuota(status), free.WaitlistEligible)
	failure.Details.ProjectUUID = status.ProjectUuid.String()
	return &failure
}

func freeClaimRefusal(err error, id string) *environmentFailure {
	api, ok := errors.AsType[*portalapi.CLIAPIError](err)
	if !ok || !strings.HasPrefix(api.Code, "FREE_") {
		return nil
	}
	eligible := api.Details != nil && api.Details.WaitlistEligible != nil && *api.Details.WaitlistEligible
	failure := freeCreationFailure(api.Code, freeRefusalQuota(api), eligible)
	failure.Details.ProjectUUID = id
	failure.Details.Status = api.HTTPError.StatusCode
	if api.SupportUrl != nil {
		failure.SupportURL = safeEnvironmentSupportURL(*api.SupportUrl)
	}
	return &failure
}

func addFreeChoice(out *availableEnvironmentsOutput, status *portalapi.GetProjectEnvironmentStatusResponse) {
	free := status.FreeOption
	if free == nil {
		return
	}
	id := environmentValue(free.OptionId)
	if failure := freeOfferFailure(status); failure != nil {
		out.Blockers = append(out.Blockers, environmentBlockerOutput{Code: failure.Code, Message: failure.Message + " " + failure.NextStep, Family: "free", OptionID: id})
		out.Quota = failure.Details.Quota
		out.WaitlistEligible = failure.Details.WaitlistEligible
		return
	}
	out.Options = append(out.Options, environmentOptionOutput{OptionID: id, Family: "free", AvailableCount: &free.AvailableCount})
}
