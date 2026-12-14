/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/metaplay/cli/pkg/adminapi"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/styles"
)

// resolveAdminAPIClient returns a client for the admin API of the environment's game server, and
// the environment's config. environment is the ENVIRONMENT argument, a name or an id.
func resolveAdminAPIClient(ctx context.Context, environment string) (*adminapi.Client, *metaproj.ProjectEnvironmentConfig, error) {
	project, err := tryResolveProject()
	if err != nil {
		return nil, nil, err
	}
	envConfig, tokenSet, err := resolveEnvironment(ctx, project, environment)
	if err != nil {
		return nil, nil, err
	}
	return adminapi.NewClient(tokenSet, envConfig.GetAdminAPIBaseURL()), envConfig, nil
}

// findActiveEntry returns the active entry, or nil if none is active.
func findActiveEntry(entries []adminapi.GameConfigOrLocalizationEntry) *adminapi.GameConfigOrLocalizationEntry {
	for ndx := range entries {
		if entries[ndx].IsActive {
			return &entries[ndx]
		}
	}
	return nil
}

// findEntryByID returns the entry with the id, or nil if there is none.
func findEntryByID(entries []adminapi.GameConfigOrLocalizationEntry, id string) *adminapi.GameConfigOrLocalizationEntry {
	for ndx := range entries {
		if entries[ndx].ID == id {
			return &entries[ndx]
		}
	}
	return nil
}

// printEntriesJSON prints the entries to stdout as a JSON array, each entry as the server sent it.
func printEntriesJSON(entries []adminapi.GameConfigOrLocalizationEntry) error {
	raws := make([]json.RawMessage, len(entries))
	for ndx, entry := range entries {
		raws[ndx] = entry.Raw
	}
	return printJSON(raws)
}

// renderEntryTable lays out the entries as a text table, marking the active one with '*'.
func renderEntryTable(entries []adminapi.GameConfigOrLocalizationEntry) []string {
	columns := []textColumn{
		{heading: " ", style: styles.RenderSuccess},
		{heading: "ID", style: styles.RenderTechnical},
		{heading: "NAME"},
		{heading: "STATUS"},
		{heading: "BUILT"},
		{heading: "PUBLISHED"},
	}
	rows := make([][]string, len(entries))
	for ndx, entry := range entries {
		marker := ""
		if entry.IsActive {
			marker = "*"
		}
		rows[ndx] = []string{
			marker,
			entry.ID,
			orDash(entry.Name),
			renderEntryStatus(entry),
			renderEntryTime(&entry.BuildStartedAt),
			renderEntryTime(entry.PublishedAt),
		}
	}
	return renderTextTable(columns, rows)
}

// renderEntryDetails lays out an entry's details as lines of text.
func renderEntryDetails(entry adminapi.GameConfigOrLocalizationEntry) []string {
	active := "no"
	if entry.IsActive {
		active = styles.RenderSuccess("yes")
	}
	lines := []string{
		fmt.Sprintf("ID:           %s", styles.RenderTechnical(entry.ID)),
		fmt.Sprintf("Name:         %s", orDash(entry.Name)),
		fmt.Sprintf("Description:  %s", strings.ReplaceAll(orDash(entry.Description), "\n", "\n              ")),
		fmt.Sprintf("Active:       %s", active),
		fmt.Sprintf("Status:       %s", renderEntryStatus(entry)),
		fmt.Sprintf("Source:       %s", orDash(entry.Source)),
		fmt.Sprintf("Built:        %s", renderEntryTime(&entry.BuildStartedAt)),
		fmt.Sprintf("Published:    %s", renderEntryTime(entry.PublishedAt)),
		fmt.Sprintf("Unpublished:  %s", renderEntryTime(entry.UnpublishedAt)),
	}
	if len(entry.PublishBlockingErrors) > 0 {
		lines = append(lines, "", styles.RenderError("Errors that block publishing:"))
		for _, blockingErr := range entry.PublishBlockingErrors {
			lines = append(lines, "  - "+renderPublishBlockingError(blockingErr))
		}
	}
	return lines
}

// renderEntryStatus returns the entry's build status, with '(archived)' if it is archived.
func renderEntryStatus(entry adminapi.GameConfigOrLocalizationEntry) string {
	status := orDash(entry.BestEffortStatus)
	if entry.IsArchived {
		status += " (archived)"
	}
	return status
}

// renderPublishBlockingError returns the error's type, with its message or the first line of its
// exception if it has one.
func renderPublishBlockingError(blockingErr adminapi.PublishBlockingError) string {
	text := blockingErr.ErrorType
	detail := blockingErr.Message
	if detail == "" {
		detail, _, _ = strings.Cut(strings.TrimSpace(blockingErr.FullException), "\n")
	}
	if detail != "" {
		text += ": " + strings.TrimSpace(detail)
	}
	return text
}

// renderEntryTime returns the time in UTC, or '-' if there is none.
func renderEntryTime(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return formatTime(*t)
}

func orDash(str string) string {
	if str == "" {
		return "-"
	}
	return str
}
