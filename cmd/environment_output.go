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
	"time"

	"github.com/dustin/go-humanize"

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
	FreeTeardown    string               `json:"freeTeardown,omitempty"`
	Infrastructure  infrastructureOutput `json:"infrastructure"`
	Deployment      deploymentOutput     `json:"deployment"`
	Partial         bool                 `json:"partial"`
}

type environmentInspectionOutput struct {
	environmentProjectOutput
	environmentOutput
	NextStep   string                     `json:"nextStep,omitempty"`
	SupportURL string                     `json:"supportUrl,omitempty"`
	Versions   *environmentVersionsOutput `json:"versions,omitempty"`
	Details    *environmentDetailsOutput  `json:"details,omitempty"`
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

// nameWithID labels a project or an environment for people. The ID follows
// the display name because later commands take it.
func nameWithID(name, id string) string {
	if name == "" || name == id {
		return id
	}
	if id == "" {
		return name
	}
	return name + " (" + id + ")"
}

// inspectEnvironmentCommand is a command that finds the environment from any
// directory. An ID alone is looked up in the current directory's project
// first, so name the project with it. A UUID needs no project.
func inspectEnvironmentCommand(environmentID, projectID, environmentUUID string) string {
	if environmentID == "" || projectID == "" {
		return "metaplay get env " + cmp.Or(environmentUUID, environmentID)
	}
	return "metaplay get env " + environmentID + " --project-id " + projectID
}

// Text views open with a blank line, separate their sections with one and
// close with one, as the other listing commands do.
func writeEnvironmentSection(b *strings.Builder, title string, suffix ...string) {
	fmt.Fprintln(b)
	fmt.Fprintln(b, strings.TrimSpace(styles.RenderTitle(title)+" "+strings.Join(suffix, " ")))
}

// Align the labels of one section and skip fields without a value.
func writeEnvironmentFields(b *strings.Builder, fields [][2]string) {
	width := 0
	for _, field := range fields {
		if field[1] != "" {
			width = max(width, len(field[0]))
		}
	}
	for _, field := range fields {
		if field[1] != "" {
			fmt.Fprintf(b, "  %-*s %s\n", width+1, field[0]+":", styles.RenderTechnical(field[1]))
		}
	}
}

func writeEnvironmentNote(b *strings.Builder, text string) {
	fmt.Fprintln(b)
	fmt.Fprintln(b, styles.RenderMuted("  "+text))
}

const environmentPartialNote = "Partial results. Some status information is unavailable."

// The portal reports times in more than one layout. Show people a relative
// time and the UTC minute. An unreadable value passes through unchanged.
func environmentTimeText(raw string) string {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return raw
	}
	return humanize.Time(t) + " (" + t.UTC().Format("2006-01-02 15:04 UTC") + ")"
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

// environmentStatusText words a reported state for people. JSON keeps the
// portal's values, and the text views compare those before wording them.
func environmentStatusText(status string) string {
	switch status {
	case "-":
		return status
	case "creating":
		return "provisioning"
	case "not-provisioned":
		return "not provisioned"
	case "destroying", "tearing_down":
		return "deleting"
	case "destroying-failed":
		return "deletion failed"
	case "pending-removal":
		return "pending deletion"
	case "released":
		return "deleted"
	case "absent":
		return "not deployed"
	case "restricted":
		return "no access"
	}
	return strings.NewReplacer("_", " ", "-", " ").Replace(status)
}

func (e environmentOutput) familyText() string {
	if e.Family == nil && e.FreeState != "" {
		return freeOptionLabel
	}
	return cmp.Or(environmentValue(e.Family), "-")
}

func (e environmentOutput) statusText() (string, string) {
	infra, server := e.Infrastructure.Status, e.Deployment.Status
	if e.FreeState == "released" && e.FreeTeardown != "" {
		infra = "unknown"
	} else if e.FreeState != "" && e.FreeState != "running" {
		infra = e.FreeState
	}
	if !e.serverExpected() {
		server = "-"
	}
	return infra, server
}

// Report every readable time in UTC, whatever layout the portal used.
func normalizeEnvironmentTime(raw *string) *string {
	if raw == nil {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, *raw)
	if err != nil {
		return raw
	}
	normalized := t.UTC().Format(time.RFC3339Nano)
	return &normalized
}

func (e *environmentOutput) observe(infra, server string, last *string) {
	e.Infrastructure.Status = cmp.Or(infra, "unknown")
	e.Deployment = deploymentOutput{cmp.Or(server, "unknown"), normalizeEnvironmentTime(last)}
	partial := func(status string) bool {
		switch status {
		case "error", "unknown", "unreachable", "restricted", "disconnected", "legacy":
			return true
		}
		return false
	}
	e.Partial = partial(e.Infrastructure.Status) || (e.serverExpected() && partial(e.Deployment.Status))
}

func writeEnvironmentOverview(w io.Writer, status *portalapi.GetProjectEnvironmentStatusResponse, projectName string, available bool, format string) error {
	if available {
		return writeAvailableEnvironments(w, status, projectName, format)
	}
	project := environmentProjectOutput{status.ProjectId, status.ProjectUuid.String()}
	out := environmentOverviewOutput{
		environmentProjectOutput: project, PortalURL: status.PortalUrl,
		Environments: make([]environmentOutput, 0, len(status.Environments)),
	}
	for _, item := range status.Environments {
		e := environmentOutput{
			EnvironmentID: item.EnvironmentId, EnvironmentUUID: item.EnvironmentUuid.String(),
			Name: item.Name, Family: item.Family, Size: item.Size,
			StackDomain: item.StackDomain, PortalURL: item.PortalUrl,
			Lifecycle: string(item.Lifecycle), FreeState: environmentValue(item.FreeState), FreeTeardown: environmentValue(item.FreeTeardown),
		}
		e.observe(string(item.Infrastructure.Status), string(item.Deployment.Status), item.Deployment.LastDeployedAt)
		out.Environments = append(out.Environments, e)
		out.Partial = out.Partial || e.Partial
	}
	if format == "json" {
		return writeEnvironmentJSON(w, out)
	}
	var b strings.Builder
	writeEnvironmentSection(&b, "Environments", "in", nameWithID(projectName, out.ProjectID))
	fmt.Fprintln(&b)
	var rows [][]string
	for _, e := range out.Environments {
		infra, server := e.statusText()
		rows = append(rows, []string{e.Name, cmp.Or(e.EnvironmentID, "-"), e.familyText(), cmp.Or(environmentValue(e.Size), "-"), environmentStatusText(infra), environmentStatusText(server)})
	}
	if len(rows) == 0 {
		fmt.Fprintln(&b, "  No visible environments.")
	} else {
		columns := []textColumn{{"NAME", nil}, {"ID", styles.RenderTechnical}, {"FAMILY", nil}, {"SIZE", nil}, {"INFRA", nil}, {"SERVER", nil}}
		fmt.Fprintln(&b, strings.Join(renderTextTable(columns, rows), "\n"))
		writeEnvironmentNote(&b, "Inspect one with '"+inspectEnvironmentCommand("ID", out.ProjectID, "ID")+"'.")
		if out.Partial {
			fmt.Fprintln(&b, styles.RenderMuted("  "+environmentPartialNote))
		}
	}
	fmt.Fprintln(&b)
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

func writeEnvironmentInspection(w io.Writer, status *portalapi.GetEnvironmentResponse, projectName string, details *environmentDetailsOutput, format string) error {
	out := environmentInspectionOutput{
		environmentProjectOutput: environmentProjectOutput{environmentValue(status.ProjectId), status.ProjectUuid.String()},
		environmentOutput: environmentOutput{
			EnvironmentID: status.EnvironmentId, EnvironmentUUID: status.EnvironmentUuid.String(),
			Name: status.Name, Family: status.Family, Size: status.Size,
			StackDomain: status.StackDomain, PortalURL: status.PortalUrl,
			Lifecycle: string(status.Lifecycle), FreeState: environmentValue(status.FreeState), FreeTeardown: environmentValue(status.FreeTeardown),
		},
		Details: details,
	}
	if out.FreeState == "tearing_down" || out.FreeState == "released" || out.FreeTeardown != "" {
		switch blocker := deletionBlocker(status); {
		case blocker != "":
			failure := deletionFailure(status, blocker)
			out.NextStep, out.SupportURL = failure.NextStep, failure.SupportURL
		case out.FreeState == "released":
			out.NextStep = "Refresh the local environment list with 'metaplay update project-environments'."
		case canConfirmRelease(status) && out.FreeTeardown == "retryable":
			out.NextStep = "The stack reports no infrastructure. To retry and check for release, run 'metaplay delete env " + out.EnvironmentUUID + "'. " + removalRetryWarning
		case canConfirmRelease(status):
			out.NextStep = "The stack reports no infrastructure. To confirm release, run 'metaplay delete env " + out.EnvironmentUUID + "'."
		case out.FreeTeardown == "retryable":
			out.NextStep = "Removal was not acknowledged. To retry, confirm deletion again with 'metaplay delete env " + out.EnvironmentUUID + "'."
		default:
			out.NextStep = "Release is unconfirmed. Check again later with 'metaplay get env " + out.EnvironmentUUID + "'."
		}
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
	writeEnvironmentSection(&b, "Environment")
	// An active environment needs no remark. Other states do.
	state := ""
	if out.Lifecycle != "active" {
		state = environmentStatusText(cmp.Or(out.Lifecycle, "unknown"))
	}
	writeEnvironmentFields(&b, [][2]string{
		{"Name", out.Name}, {"ID", out.EnvironmentID}, {"UUID", out.EnvironmentUUID},
		{"Project", nameWithID(projectName, cmp.Or(out.ProjectID, out.ProjectUUID))},
		{"State", state}, {"Removal", environmentStatusText(out.FreeTeardown)}, {"Portal", out.PortalURL},
	})
	writeEnvironmentSection(&b, "Infrastructure")
	infra, server := out.statusText()
	if canConfirmRelease(status) {
		infra = "not provisioned (release unconfirmed)"
	}
	writeEnvironmentFields(&b, [][2]string{
		{"Stack", cmp.Or(out.StackDomain, "unknown")},
		{"Family", out.familyText()}, {"Size", cmp.Or(environmentValue(out.Size), "-")},
		{"Status", environmentStatusText(infra)},
	})
	writeEnvironmentSection(&b, "Game server")
	last := environmentValue(out.Deployment.LastDeployedAt)
	if last == "" && (server == "absent" || server == "-") {
		last = "-"
	} else if last != "" {
		last = environmentTimeText(last)
	}
	fields := [][2]string{{"Status", environmentStatusText(server)}, {"Last deployment", cmp.Or(last, "unknown")}}
	if v := out.Versions; v != nil {
		fields = append(fields, [2]string{"Helm", v.Helm.text()}, [2]string{"SDK", v.SDK.text()}, [2]string{".NET", v.Dotnet.text()})
	}
	writeEnvironmentFields(&b, fields)
	if details != nil {
		details.writeText(&b)
	}
	if out.Partial {
		writeEnvironmentNote(&b, environmentPartialNote)
	}
	if out.NextStep != "" {
		writeEnvironmentSection(&b, "Next steps")
		writeEnvironmentNote(&b, out.NextStep)
		if out.SupportURL != "" {
			writeEnvironmentNote(&b, out.SupportURL)
		}
	} else if server == "-" {
		writeEnvironmentSection(&b, "Next steps")
		fmt.Fprintln(&b, "  Check again with", styles.RenderPrompt(inspectEnvironmentCommand(out.EnvironmentID, out.ProjectID, out.EnvironmentUUID)))
	} else if server == "absent" {
		writeEnvironmentSection(&b, "Next steps")
		if out.Infrastructure.Status == "ready" {
			fmt.Fprintln(&b, "  For deployment instructions, run", styles.RenderPrompt("metaplay deploy server --help"))
		} else {
			fmt.Fprintln(&b, "  Check infrastructure status in the portal before deploying a game server.")
		}
	} else if out.EnvironmentID != "" {
		writeEnvironmentSection(&b, "Next steps")
		fmt.Fprintln(&b, " ", styles.RenderPrompt("metaplay get server-info "+out.EnvironmentID))
		fmt.Fprintln(&b, " ", styles.RenderPrompt("metaplay debug server-status "+out.EnvironmentID))
		fmt.Fprintln(&b, styles.RenderMuted("  Run these in the project directory. They use the stack that metaplay-project.yaml"))
		fmt.Fprintln(&b, styles.RenderMuted("  names for this environment ID, so check that it is "+cmp.Or(out.StackDomain, "this stack")+"."))
	}
	fmt.Fprintln(&b)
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

// Option is the label people type. OptionID stays the exact identity.
type environmentOptionOutput struct {
	Option         string `json:"option"`
	OptionID       string `json:"optionId"`
	Family         string `json:"family"`
	Size           string `json:"size,omitempty"`
	AvailableCount *int   `json:"availableCount"`
}

type environmentBlockerOutput struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Option   string `json:"option,omitempty"`
	OptionID string `json:"optionId,omitempty"`
	Family   string `json:"family,omitempty"`
	Size     string `json:"size,omitempty"`
	// The text view shows these in place of Message, one per line.
	lines []string
}

// environmentOptionLabel joins family and size, such as development-small.
// A family without sizes is its own label.
func environmentOptionLabel(family, size string) string {
	label := strings.ToLower(strings.TrimSpace(family))
	if size = strings.ToLower(strings.TrimSpace(size)); size != "" && label != "" {
		label += "-" + size
	}
	return strings.Join(strings.Fields(label), "-")
}

func newEnvironmentOption(optionID, family, size string, count *int) environmentOptionOutput {
	return environmentOptionOutput{Option: environmentOptionLabel(family, size), OptionID: optionID, Family: family, Size: size, AvailableCount: count}
}

// Labels are unique unless two exact options share family and size.
func ambiguousEnvironmentLabels(options []environmentOptionOutput) map[string]bool {
	seen, repeated := map[string]bool{}, map[string]bool{}
	for _, option := range options {
		if seen[option.Option] {
			repeated[option.Option] = true
		}
		seen[option.Option] = true
	}
	return repeated
}

func (out *availableEnvironmentsOutput) block(option environmentOptionOutput, code string) {
	var message string
	// The portal spells these reasons in several styles. Report them the way
	// error codes are spelled.
	switch code {
	case "permission-required":
		code = "PERMISSION_REQUIRED"
		message = "Ask an administrator for permission to create environments."
	case "capacityExhausted", "capacity-unavailable":
		code = "CAPACITY_UNAVAILABLE"
		message = "No capacity is available. Check the project in the portal."
	case "planEnding", "incompleteTerms":
		code = "ADMINISTRATOR_REQUIRED"
		message = "Ask a project administrator to review availability in the portal."
	case "billing-unavailable":
		code = "TEMPORARILY_UNAVAILABLE"
		message = "Capacity is temporarily unavailable. Try again later."
	default:
		code = "UNAVAILABLE"
		message = "Check availability in the portal."
	}
	out.Blockers = append(out.Blockers, environmentBlockerOutput{Code: code, Message: message, Option: option.Option, OptionID: option.OptionID, Family: option.Family, Size: option.Size})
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
		collectEnvironmentOption(&out, newEnvironmentOption(item.OptionId, string(item.Family), item.Size, item.AvailableCount), item.Blockers, allowed)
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

func writeAvailableEnvironments(w io.Writer, status *portalapi.GetProjectEnvironmentStatusResponse, projectName, format string) error {
	out := availableEnvironmentChoices(status)
	if format == "json" {
		return writeEnvironmentJSON(w, out)
	}
	var b strings.Builder
	writeAvailableEnvironmentsText(&b, out, projectName)
	fmt.Fprintln(&b)
	_, err := io.WriteString(w, b.String())
	return err
}

func writeAvailableEnvironmentsText(b *strings.Builder, out availableEnvironmentsOutput, projectName string) {
	writeEnvironmentSection(b, "Available environments", "in", nameWithID(projectName, out.ProjectID))
	fmt.Fprintln(b)
	repeated := ambiguousEnvironmentLabels(out.Options)
	columns := []textColumn{{"OPTION", styles.RenderTechnical}, {"AVAILABLE", nil}}
	if len(repeated) > 0 {
		columns = append(columns, textColumn{"OPTION ID", nil})
	}
	var rows [][]string
	for _, option := range out.Options {
		count := "unlimited"
		if option.AvailableCount != nil {
			count = strconv.Itoa(*option.AvailableCount)
		}
		row := []string{option.Option, count}
		if len(repeated) > 0 {
			id := ""
			if repeated[option.Option] {
				id = option.OptionID
			}
			row = append(row, id)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		fmt.Fprintln(b, "  No environments available.")
	} else {
		fmt.Fprintln(b, strings.Join(renderTextTable(columns, rows), "\n"))
	}
	writeUnavailableEnvironments(b, out)
}

func writeUnavailableEnvironments(b *strings.Builder, out availableEnvironmentsOutput) {
	if len(out.Blockers) == 0 {
		return
	}
	writeEnvironmentSection(b, "Unavailable")
	for _, blocker := range out.Blockers {
		label, indent := blocker.Option, "  "
		if label != "" {
			indent += strings.Repeat(" ", len(label)+2)
			label = styles.RenderTechnical(label) + ": "
		}
		lines := blocker.lines
		if len(lines) == 0 {
			lines = []string{blocker.Message}
		}
		fmt.Fprintln(b, "  "+label+lines[0])
		for _, line := range lines[1:] {
			fmt.Fprintln(b, indent+line)
		}
	}
	if out.PortalURL != "" {
		writeEnvironmentNote(b, "Project in the portal: "+out.PortalURL)
	}
}
