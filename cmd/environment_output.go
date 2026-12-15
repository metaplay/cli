/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
)

type environmentProjectOutput struct {
	ProjectID   string `json:"projectId,omitempty"`
	ProjectUUID string `json:"projectUuid"`
}

type environmentOverviewOutput struct {
	environmentProjectOutput
	PortalURL    string              `json:"portalUrl"`
	Environments []environmentOutput `json:"environments"`
	Partial      bool                `json:"partial"`
}

type infrastructureOutput struct {
	Status string `json:"status"`
}

type deploymentOutput struct {
	Status         string  `json:"status"`
	LastDeployedAt *string `json:"lastDeployedAt,omitempty"`
}

type environmentOutput struct {
	EnvironmentID   string               `json:"environmentId"`
	EnvironmentUUID string               `json:"environmentUuid"`
	Name            string               `json:"name"`
	Family          *string              `json:"family,omitempty"`
	Size            *string              `json:"size,omitempty"`
	StackDomain     string               `json:"stackDomain"`
	PortalURL       string               `json:"portalUrl"`
	Lifecycle       string               `json:"lifecycle"`
	FreeState       string               `json:"freeState,omitempty"`
	Infrastructure  infrastructureOutput `json:"infrastructure"`
	Deployment      deploymentOutput     `json:"deployment"`
	Partial         bool                 `json:"partial"`
}

type environmentInspectionOutput struct {
	environmentProjectOutput
	environmentOutput
	Versions *environmentVersionsOutput `json:"versions,omitempty"`
	Details  *environmentDetailsOutput  `json:"details,omitempty"`
}

type environmentVersionsOutput struct {
	Helm   environmentVersionOutput `json:"helm"`
	SDK    environmentVersionOutput `json:"sdk"`
	Dotnet environmentVersionOutput `json:"dotnet"`
}

type environmentVersionOutput struct {
	Current         *string `json:"current,omitempty"`
	Latest          *string `json:"latest,omitempty"`
	UpdateAvailable *bool   `json:"updateAvailable,omitempty"`
}

func environmentValue[T ~string](s *T) string {
	if s == nil {
		return ""
	}
	return string(*s)
}

func writeEnvironmentJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

// Keep the original observations in JSON even when a server cannot be
// expected to be running. Only the text view substitutes a dash.
func (e environmentOutput) serverExpected() bool {
	return e.FreeState != "sleeping" && e.FreeState != "provisioning" && e.Infrastructure.Status != "creating" && e.Infrastructure.Status != "not-provisioned"
}

func (e environmentOutput) statusText() (string, string) {
	infra, server := e.Infrastructure.Status, e.Deployment.Status
	if e.FreeState != "" && e.FreeState != "running" {
		infra = e.FreeState
	}
	if !e.serverExpected() {
		server = "-"
	}
	return infra, server
}

func (e *environmentOutput) observe(infra, server string, last *string) {
	e.Infrastructure.Status = cmp.Or(infra, "unknown")
	e.Deployment = deploymentOutput{cmp.Or(server, "unknown"), last}
	partial := func(status string) bool {
		switch status {
		case "error", "unknown", "unreachable", "restricted", "disconnected", "legacy":
			return true
		}
		return false
	}
	e.Partial = partial(e.Infrastructure.Status) || (e.serverExpected() && partial(e.Deployment.Status))
}

func writeEnvironmentOverview(w io.Writer, status *portalapi.GetProjectEnvironmentStatusResponse, available bool, format string) error {
	project := environmentProjectOutput{status.ProjectId, status.ProjectUuid.String()}
	if available {
		return writeAvailableEnvironments(w, status, format)
	}
	out := environmentOverviewOutput{
		environmentProjectOutput: project, PortalURL: status.PortalUrl,
		Environments: make([]environmentOutput, 0, len(status.Environments)),
	}
	for _, item := range status.Environments {
		e := environmentOutput{
			EnvironmentID: item.EnvironmentId, EnvironmentUUID: item.EnvironmentUuid.String(),
			Name: item.Name, Family: item.Family, Size: item.Size,
			StackDomain: item.StackDomain, PortalURL: item.PortalUrl,
			Lifecycle: string(item.Lifecycle), FreeState: environmentValue(item.FreeState),
		}
		e.observe(string(item.Infrastructure.Status), string(item.Deployment.Status), item.Deployment.LastDeployedAt)
		out.Environments = append(out.Environments, e)
		out.Partial = out.Partial || e.Partial
	}
	if format == "json" {
		return writeEnvironmentJSON(w, out)
	}
	var b strings.Builder
	fmt.Fprintln(&b, styles.RenderTitle("Environments"), out.ProjectID)
	var rows [][]string
	for _, e := range out.Environments {
		infra, server := e.statusText()
		rows = append(rows, []string{e.Name, cmp.Or(environmentValue(e.Family), "-"), cmp.Or(environmentValue(e.Size), "-"), infra, server})
	}
	if len(rows) == 0 {
		fmt.Fprintln(&b, "  No visible environments.")
	} else {
		columns := []textColumn{{"Name", styles.RenderTechnical}, {"Family", nil}, {"Size", nil}, {"Environment", nil}, {"Server", nil}}
		fmt.Fprintln(&b, strings.Join(renderTextTable(columns, rows), "\n"))
	}
	if out.Partial {
		fmt.Fprintln(&b, "Partial results. Some status information is unavailable.")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func (v environmentVersionOutput) text() string {
	current := cmp.Or(environmentValue(v.Current), "unknown")
	if v.UpdateAvailable != nil && *v.UpdateAvailable {
		if latest := environmentValue(v.Latest); latest != "" {
			return current + " (update available to " + latest + ")"
		}
		return current + " (update available)"
	}
	return current
}

func writeEnvironmentInspection(w io.Writer, status *portalapi.GetEnvironmentResponse, details *environmentDetailsOutput, format string) error {
	out := environmentInspectionOutput{
		environmentProjectOutput: environmentProjectOutput{environmentValue(status.ProjectId), status.ProjectUuid.String()},
		environmentOutput: environmentOutput{
			EnvironmentID: status.EnvironmentId, EnvironmentUUID: status.EnvironmentUuid.String(),
			Name: status.Name, Family: status.Family, Size: status.Size,
			StackDomain: status.StackDomain, PortalURL: status.PortalUrl,
			Lifecycle: string(status.Lifecycle), FreeState: environmentValue(status.FreeState),
		},
		Details: details,
	}
	out.observe(string(status.Infrastructure.Status), string(status.Deployment.Status), status.Deployment.LastDeployedAt)
	if details != nil && !details.Available {
		out.Partial = true
	}
	if v := status.Versions; v != nil {
		out.Versions = &environmentVersionsOutput{Helm: environmentVersionOutput(v.Helm), SDK: environmentVersionOutput(v.Sdk), Dotnet: environmentVersionOutput(v.Dotnet)}
	}
	if format == "json" {
		return writeEnvironmentJSON(w, out)
	}
	var b strings.Builder
	fmt.Fprintln(&b, styles.RenderTitle("Portal"))
	fmt.Fprintf(&b, "  Name: %s\n  Environment ID: %s\n", out.Name, out.EnvironmentID)
	fmt.Fprintf(&b, "  Environment UUID: %s\n", out.EnvironmentUUID)
	if out.ProjectID != "" {
		fmt.Fprintf(&b, "  Project ID: %s\n", out.ProjectID)
	}
	fmt.Fprintf(&b, "  Project UUID: %s\n", out.ProjectUUID)
	fmt.Fprintf(&b, "  Lifecycle: %s\n  %s\n", cmp.Or(out.Lifecycle, "unknown"), out.PortalURL)
	fmt.Fprintln(&b, "\n"+styles.RenderTitle("Infrastructure"))
	fmt.Fprintf(&b, "  Stack domain: %s\n", cmp.Or(out.StackDomain, "unknown"))
	fmt.Fprintf(&b, "  Family: %s\n  Size: %s\n  Status: %s\n", cmp.Or(environmentValue(out.Family), "-"), cmp.Or(environmentValue(out.Size), "-"), out.Infrastructure.Status)
	if out.FreeState != "" {
		fmt.Fprintf(&b, "  State: %s\n", out.FreeState)
	}
	fmt.Fprintln(&b, "\n"+styles.RenderTitle("Game server"))
	_, server := out.statusText()
	fmt.Fprintf(&b, "  Status: %s\n", server)
	last := environmentValue(out.Deployment.LastDeployedAt)
	if last == "" && (server == "absent" || server == "-") {
		last = "-"
	}
	fmt.Fprintf(&b, "  Last deployment: %s\n", cmp.Or(last, "unknown"))
	if v := out.Versions; v != nil {
		fmt.Fprintf(&b, "  Helm: %s\n  SDK: %s\n  .NET: %s\n", v.Helm.text(), v.SDK.text(), v.Dotnet.text())
	}
	if out.Partial {
		fmt.Fprintln(&b, "Partial results. Some status information is unavailable.")
	}
	if details != nil {
		if err := details.writeText(&b); err != nil {
			return err
		}
	}
	if server == "-" {
		fmt.Fprintln(&b, "\nCheck again with", styles.RenderPrompt("metaplay get env "+out.EnvironmentUUID))
	} else if server == "absent" {
		if out.Infrastructure.Status == "ready" {
			fmt.Fprintln(&b, "\nFor deployment instructions, run", styles.RenderPrompt("metaplay deploy server --help"))
		} else {
			fmt.Fprintln(&b, "\nCheck infrastructure status in the Portal before deploying a game server.")
		}
	} else if out.EnvironmentID != "" {
		fmt.Fprintln(&b, "\n"+styles.RenderTitle("Next commands"))
		fmt.Fprintln(&b, "  Verify that the environment ID and stack domain in metaplay-project.yaml match this environment first.")
		fmt.Fprintln(&b, "  These commands can target a different stack with the same environment ID.")
		fmt.Fprintln(&b, " ", styles.RenderPrompt("metaplay get server-info "+out.EnvironmentID))
		fmt.Fprintln(&b, " ", styles.RenderPrompt("metaplay debug server-status "+out.EnvironmentID))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

type availableEnvironmentsOutput struct {
	Quota            *environmentQuotaOutput `json:"quota,omitempty"`
	WaitlistEligible bool                    `json:"waitlistEligible,omitempty"`
	environmentProjectOutput
	PortalURL string                     `json:"portalUrl"`
	Options   []environmentOptionOutput  `json:"options"`
	Blockers  []environmentBlockerOutput `json:"blockers"`
}

type environmentOptionOutput struct {
	OptionID       string `json:"optionId"`
	Family         string `json:"family"`
	Size           string `json:"size,omitempty"`
	AvailableCount *int   `json:"availableCount"`
}

type environmentBlockerOutput struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	OptionID string `json:"optionId,omitempty"`
	Family   string `json:"family,omitempty"`
	Size     string `json:"size,omitempty"`
}

func (out *availableEnvironmentsOutput) block(option environmentOptionOutput, code string) {
	var message string
	switch code {
	case "permission-required":
		message = "Ask an administrator for permission to create environments."
	case "capacityExhausted", "capacity-unavailable":
		message = "No capacity is available. Check the project in the Portal."
	case "planEnding", "incompleteTerms":
		code = "administrator_required"
		message = "Ask a project administrator to review availability in the Portal."
	case "billing-unavailable":
		code = "temporarily_unavailable"
		message = "Capacity is temporarily unavailable. Try again later."
	default:
		code = "unavailable"
		message = "Check availability in the Portal."
	}
	out.Blockers = append(out.Blockers, environmentBlockerOutput{code, message, option.OptionID, option.Family, option.Size})
}

// An option ID identifies an exact choice. Different IDs can have identical
// family and size. A null count means that the option has no numeric limit.
func collectEnvironmentOption(out *availableEnvironmentsOutput, option environmentOptionOutput, blockers []portalapi.GetProjectEnvironmentStatusResponseCreationOptionsBlockers, allowed bool) {
	for _, reason := range blockers {
		out.block(option, string(reason))
	}
	if len(blockers) > 0 || !allowed {
		return
	}
	if option.AvailableCount != nil && *option.AvailableCount <= 0 {
		out.block(option, "capacityExhausted")
		return
	}
	if option.OptionID == "" {
		out.block(option, "unavailable")
		return
	}
	for i, existing := range out.Options {
		if existing.OptionID == option.OptionID {
			if existing.AvailableCount == nil || option.AvailableCount == nil {
				out.Options[i].AvailableCount = nil
			} else {
				count := *existing.AvailableCount + *option.AvailableCount
				out.Options[i].AvailableCount = &count
			}
			return
		}
	}
	out.Options = append(out.Options, option)
}

func availableEnvironmentChoices(status *portalapi.GetProjectEnvironmentStatusResponse) availableEnvironmentsOutput {
	project := environmentProjectOutput{status.ProjectId, status.ProjectUuid.String()}
	out := availableEnvironmentsOutput{
		environmentProjectOutput: project, PortalURL: status.PortalUrl,
		Options: []environmentOptionOutput{}, Blockers: []environmentBlockerOutput{},
	}
	allowed := status.CreateEnvironment.Available
	for _, item := range status.CreationOptions {
		collectEnvironmentOption(&out, environmentOptionOutput{item.OptionId, string(item.Family), item.Size, item.AvailableCount}, item.Blockers, allowed)
	}
	addFreeChoice(&out, status)
	if !allowed {
		reason := environmentValue(status.CreateEnvironment.Reason)
		if reason != "capacity-unavailable" || len(out.Blockers) == 0 {
			out.block(environmentOptionOutput{}, reason)
		}
	}
	return out
}

func writeAvailableEnvironments(w io.Writer, status *portalapi.GetProjectEnvironmentStatusResponse, format string) error {
	out := availableEnvironmentChoices(status)
	if format == "json" {
		return writeEnvironmentJSON(w, out)
	}
	var b strings.Builder
	fmt.Fprintln(&b, styles.RenderTitle("Available environments"), out.ProjectID)
	var rows [][]string
	for _, option := range out.Options {
		count := "unlimited"
		if option.AvailableCount != nil {
			count = strconv.Itoa(*option.AvailableCount)
		}
		rows = append(rows, []string{option.OptionID, option.Family, cmp.Or(option.Size, "-"), count})
	}
	if len(rows) == 0 {
		fmt.Fprintln(&b, "  No environments available.")
	} else {
		columns := []textColumn{{"Option ID", styles.RenderTechnical}, {"Family", nil}, {"Size", nil}, {"Count", nil}}
		fmt.Fprintln(&b, strings.Join(renderTextTable(columns, rows), "\n"))
	}
	if len(out.Blockers) > 0 {
		fmt.Fprintln(&b, "\n"+styles.RenderTitle("Blockers"))
		for _, blocker := range out.Blockers {
			label := strings.TrimSpace(blocker.Family + " " + blocker.Size)
			if label != "" {
				label += ": "
			}
			fmt.Fprintln(&b, "  "+label+blocker.Message)
		}
		if out.Quota != nil {
			fmt.Fprintln(&b, out.Quota.text())
		}
		fmt.Fprintln(&b, "  "+out.PortalURL)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
