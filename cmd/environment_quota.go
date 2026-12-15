/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"fmt"

	"github.com/metaplay/cli/pkg/portalapi"
)

type environmentQuotaOutput struct {
	Used      int                        `json:"used"`
	Limit     int                        `json:"limit"`
	Occupants []environmentQuotaOccupant `json:"occupants"`
}

type environmentQuotaOccupant struct {
	environmentProjectOutput
	EnvironmentID   string `json:"environmentId"`
	EnvironmentUUID string `json:"environmentUuid"`
	Name            string `json:"name"`
	State           string `json:"state"`
	PortalURL       string `json:"portalUrl"`
	InspectCommand  string `json:"inspectCommand"`
}

// The portal counts all claims but only lists environments the caller can see.
func newEnvironmentQuota(used, limit int) *environmentQuotaOutput {
	return &environmentQuotaOutput{Used: used, Limit: limit, Occupants: []environmentQuotaOccupant{}}
}

func (q *environmentQuotaOutput) add(projectID, projectUUID, environmentID, environmentUUID, name, state, portalURL string) {
	q.Occupants = append(q.Occupants, environmentQuotaOccupant{
		environmentProjectOutput: environmentProjectOutput{ProjectID: projectID, ProjectUUID: projectUUID},
		EnvironmentID:            environmentID, EnvironmentUUID: environmentUUID,
		Name: name, State: state, PortalURL: portalURL,
		InspectCommand: "metaplay get env " + environmentUUID,
	})
}

func freeOfferQuota(status *portalapi.GetProjectEnvironmentStatusResponse) *environmentQuotaOutput {
	if status == nil || status.FreeOption == nil || status.FreeOption.Quota == nil {
		return nil
	}
	quota := status.FreeOption.Quota
	out := newEnvironmentQuota(quota.Used, quota.Limit)
	for _, row := range quota.Occupants {
		out.add(row.ProjectId, row.ProjectUuid.String(), row.EnvironmentId, row.EnvironmentUuid.String(), row.Name, string(row.State), row.PortalUrl)
	}
	return out
}

func freeRefusalQuota(api *portalapi.CLIAPIError) *environmentQuotaOutput {
	if api == nil || api.Details == nil || api.Details.Quota == nil {
		return nil
	}
	quota := api.Details.Quota
	out := newEnvironmentQuota(quota.Used, quota.Limit)
	for _, row := range quota.Occupants {
		out.add(row.ProjectId, row.ProjectUuid.String(), row.EnvironmentId, row.EnvironmentUuid.String(), row.Name, string(row.State), row.PortalUrl)
	}
	return out
}

func (row environmentQuotaOccupant) label() string {
	return fmt.Sprintf("%s in project %s: %s", nameWithID(row.Name, row.EnvironmentID), row.ProjectID, environmentStatusText(row.State))
}

// usage says once how much of the limit is taken and where it is counted.
func (q *environmentQuotaOutput) usage() string {
	if q == nil {
		return "You have reached your limit of free environments, counted across all your organizations."
	}
	return fmt.Sprintf("You are using %d of %d free environments, counted across all your organizations.", q.Used, q.Limit)
}

// alsoUsed states the limit beside another reason that comes first.
func (q *environmentQuotaOutput) alsoUsed() string {
	return fmt.Sprintf("You are also using %d of %d free environments, counted across all your organizations.", q.Used, q.Limit)
}

// counted names the environments that take up the limit. A listed state
// shows that a sleeping environment counts. The portal counts environments
// the caller cannot see, so say where those are.
func (q *environmentQuotaOutput) counted() []string {
	if q == nil {
		return nil
	}
	var lines []string
	for _, row := range q.Occupants {
		lines = append(lines, row.label())
	}
	switch hidden := q.Used - len(q.Occupants); {
	case hidden == 1 && len(lines) == 0:
		lines = append(lines, "It is in a project you cannot access.")
	case hidden > 1 && len(lines) == 0:
		lines = append(lines, "They are in projects you cannot access.")
	case hidden == 1:
		lines = append(lines, "One more is in a project you cannot access.")
	case hidden > 1:
		lines = append(lines, fmt.Sprintf("%d more are in projects you cannot access.", hidden))
	}
	return lines
}

// nextStep leaves removal to the caller. An environment still counts while
// it is being deleted, and one in an inaccessible project needs support.
func (q *environmentQuotaOutput) nextStep() string {
	remove := "To create another, delete one in the portal first."
	if q == nil {
		return remove
	}
	deleting := 0
	for _, row := range q.Occupants {
		if row.State == "tearing_down" {
			deleting++
		}
	}
	switch {
	case deleting == 1 && q.Used == 1:
		return "It is being deleted. Try again once that finishes."
	case deleting > 0:
		return "One is being deleted. Try again once that finishes, or delete another in the portal."
	case len(q.Occupants) == 0 && q.Used > 0:
		return "To create another, one has to be deleted first. Contact support if you cannot find it."
	}
	return remove
}
