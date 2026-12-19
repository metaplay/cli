/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"encoding/json"
	"fmt"
	"time"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/rs/zerolog/log"
)

// Output format constants used by commands that support --format.
const (
	formatText = "text"
	formatJSON = "json"
)

// validateFormat checks a --format flag value and returns a usage
// error if it is not one of the supported formats.
func validateFormat(flagFormat string) error {
	switch flagFormat {
	case formatText, formatJSON:
		return nil
	default:
		return clierrors.NewUsageErrorf("Invalid format %q", flagFormat).
			WithSuggestion("Use --format=text for human-readable output or --format=json for scripting")
	}
}

// redirectLogForJSON sends the log to stderr when the output format is JSON, so
// stdout carries only the JSON document. Progress lines, heartbeats, warnings and
// login prompts all go through the log. Call it first in Run().
func redirectLogForJSON(flagFormat string) {
	if flagFormat == formatJSON {
		log.Logger = stderrLogger
	}
}

// printJSON marshals the given value as indented JSON and writes it to
// stdout. Used by commands that support --format=json.
func printJSON(value any) error {
	out, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return clierrors.Wrap(err, "Failed to marshal output as JSON")
	}
	fmt.Println(string(out))
	return nil
}

// formatTime returns the time in UTC, eg, '2006-01-02 15:04:05 UTC', or '-' for the zero time.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format("2006-01-02 15:04:05 MST")
}
