/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"fmt"
	"strings"

	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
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

// The Portal counts all claims but only lists environments the caller can see.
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

func (q *environmentQuotaOutput) text() string {
	if q == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Your Free quota is %d/%d used across all organizations.", q.Used, q.Limit)
	b.WriteString("\nSleeping environments still count. Environments pending deletion count until teardown completes.")
	if len(q.Occupants) < q.Used {
		b.WriteString("\nSome environments that count toward your quota are hidden. Only environments you can access are listed.")
	}
	for _, row := range q.Occupants {
		fmt.Fprintf(&b, "\n  %s (%s) — %s\n    Project %s (%s)\n    %s\n    %s",
			row.Name, row.EnvironmentID, row.State, row.ProjectID, row.ProjectUUID, row.PortalURL, styles.RenderPrompt(row.InspectCommand))
	}
	return b.String()
}
