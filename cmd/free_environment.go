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

// The free family has no sizes, so its option label is the family name.
const freeOptionLabel = "free"

// An absent offer and an advertised option with a blocker require different
// guidance. Keep the shortcut out of discovery and never infer eligibility.
func freeCreationFailure(code string, quota *environmentQuotaOutput, eligible bool) environmentFailure {
	failure := environmentFailure{Code: code, Details: &environmentFailureDetails{}}
	if code == "FREE_USER_QUOTA" || (quota != nil && quota.Used > 0) {
		failure.Details.Quota = quota
	}
	switch code {
	case "FREE_USER_QUOTA":
		failure.Message = quota.usage()
		failure.labels = quota.counted()
		failure.NextStep = quota.nextStep()
	case "FREE_SHARED_CAPACITY":
		failure.Message = "All shared free capacity is in use."
		failure.NextStep = "Check availability again later."
		if eligible {
			failure.Details.WaitlistEligible = true
			failure.NextStep = "Join the waitlist in the portal, or check availability again later."
		}
	case "FREE_VERIFICATION_REQUIRED":
		failure.Message = "A free environment needs a verified email address."
		failure.NextStep = "Verify your email at " + strings.TrimRight(common.PortalBaseURL, "/") + "/user, or sign in to another account with 'metaplay auth login'."
	case "FREE_ORGANIZATION_ROLE_REQUIRED":
		failure.Message = "Only an organization owner or administrator can create a free environment."
		failure.NextStep = "Ask an organization owner to create it or to change your role."
	case "FREE_PROVISIONING_REFUSED":
		failure.Message = "The environment could not be provisioned, and your free quota is available again."
		failure.NextStep = "Check availability with 'metaplay get env --available' and try again."
	case "FREE_TEMPORARILY_UNAVAILABLE":
		failure.Message = "Free environments are temporarily unavailable."
		failure.NextStep = "Try again later, or contact support if this continues."
	default:
		failure.Code = "OPTION_UNAVAILABLE"
		failure.Message = "The free option is not available."
		failure.NextStep = "List the project's options with 'metaplay get env --available'."
	}
	// Another blocker comes first, but a reached limit would stop creation
	// next. Show it now so that fixing the first is not a surprise.
	if code != "FREE_USER_QUOTA" && code != "FREE_PROVISIONING_REFUSED" && quota != nil && quota.Limit > 0 && quota.Used >= quota.Limit {
		failure.labels = append([]string{quota.alsoUsed()}, quota.counted()...)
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
	setWaitlistGuidance(&failure)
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
	setWaitlistGuidance(&failure)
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
		blocker := environmentBlockerOutput{Code: failure.Code, Message: failure.Message + " " + failure.NextStep, Option: freeOptionLabel, Family: freeOptionLabel, OptionID: id}
		if len(failure.labels) > 0 {
			blocker.lines = slices.Concat([]string{failure.Message}, failure.labels, []string{failure.NextStep})
		}
		out.Blockers = append(out.Blockers, blocker)
		out.Quota = failure.Details.Quota
		out.WaitlistEligible = failure.Details.WaitlistEligible
		return
	}
	out.Options = append(out.Options, newEnvironmentOption(id, freeOptionLabel, "", &free.AvailableCount))
}

func setWaitlistGuidance(failure *environmentFailure) {
	if failure.Details.WaitlistEligible {
		failure.NextStep = "Check membership with " + waitlistCommand + " or join with " + waitlistCommand + " --join --project-uuid " + failure.Details.ProjectUUID + "."
	}
}
