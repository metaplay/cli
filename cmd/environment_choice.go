/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/names"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
)

// Environment IDs are generated independently of the display name.
func environmentNameMatches(requestedName, existingName string) bool {
	key := names.Slug(requestedName)
	return key != "" && key == names.Slug(existingName)
}

func checkEnvironmentName(status *portalapi.GetProjectEnvironmentStatusResponse, name string) error {
	if !names.ValidEnvironment(name) {
		return &environmentSelectionError{Code: "INVALID_NAME", Message: "Use a display name and normalized name of 2–50 characters. Try letters, numbers, spaces or hyphens."}
	}
	for _, env := range status.Environments {
		if environmentNameMatches(name, env.Name) {
			return &environmentSelectionError{Code: "NAME_CONFLICT", Message: fmt.Sprintf("An environment named %q already exists in this project. Choose another name.", env.Name)}
		}
	}
	return nil
}

func chooseEnvironmentCreation(status *portalapi.GetProjectEnvironmentStatusResponse, optionID, name string, yes, interactive bool) (environmentOptionOutput, string, error) {
	return readEnvironmentCreation(os.Stdin, os.Stderr, status, optionID, name, yes, interactive)
}

func readEnvironmentCreation(in io.Reader, out io.Writer, status *portalapi.GetProjectEnvironmentStatusResponse, optionID, name string, yes, interactive bool) (environmentOptionOutput, string, error) {
	var selected environmentOptionOutput
	if !interactive && (optionID == "" || name == "" || !yes) {
		return selected, "", clierrors.NewUsageError("Provide --option-id, --name and --yes in non-interactive mode.")
	}
	choices := availableEnvironmentChoices(status)
	cancelled := &environmentSelectionError{Code: "CANCELLED", Message: "Environment creation cancelled."}
	scanner := bufio.NewScanner(in)
	ask := func(prompt string) (string, error) {
		if _, err := fmt.Fprint(out, styles.RenderPrompt(prompt)+" "); err != nil {
			return "", err
		}
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return "", fmt.Errorf("read environment choice: %w", err)
			}
			return "", cancelled
		}
		return strings.TrimSpace(scanner.Text()), nil
	}
	if interactive && optionID == "" && len(choices.Blockers) > 0 {
		if _, err := fmt.Fprintln(out, styles.RenderTitle("Unavailable")); err != nil {
			return selected, "", err
		}
		for _, blocker := range choices.Blockers {
			if _, err := fmt.Fprintln(out, strings.TrimSpace(blocker.Family+" "+blocker.Size+" "+blocker.Message)); err != nil {
				return selected, "", err
			}
		}
	}
	if interactive && optionID == "" && choices.Quota != nil {
		if _, err := fmt.Fprintln(out, choices.Quota.text()); err != nil {
			return selected, "", err
		}
	}
	if optionID == "" && len(choices.Options) > 0 {
		if err := printEnvironmentMenu(out, choices); err != nil {
			return selected, "", err
		}
		answer, err := ask("Choose a number or press Enter to cancel")
		if err != nil {
			return selected, "", err
		}
		if answer == "" {
			return selected, "", cancelled
		}
		n, err := strconv.Atoi(answer)
		if err != nil || n < 1 {
			return selected, "", &environmentSelectionError{Code: "OPTION_UNAVAILABLE", Message: "Choose a number from the list."}
		}
		for _, option := range choices.Options {
			n -= option.selectionCount()
			if n <= 0 {
				selected = option
				break
			}
		}
	} else {
		for _, option := range choices.Options {
			if option.OptionID == optionID {
				selected = option
				break
			}
		}
	}
	if selected.OptionID == "" {
		return selected, "", &environmentSelectionError{Code: "OPTION_UNAVAILABLE", Message: "No matching environment is available. Check the project's available environments."}
	}
	if name == "" {
		var err error
		name, err = ask("Environment name (Enter to cancel)")
		if err != nil {
			return environmentOptionOutput{}, "", err
		}
		if name == "" {
			return environmentOptionOutput{}, "", cancelled
		}
	}
	name = strings.TrimSpace(name)
	if err := checkEnvironmentName(status, name); err != nil {
		return environmentOptionOutput{}, "", err
	}
	if !yes {
		answer, err := ask(fmt.Sprintf("Create %q in project %s (%s, option %s)? [y/N]", name, status.ProjectId, strings.TrimSpace(selected.Family+" "+selected.Size), selected.OptionID))
		if err != nil {
			return environmentOptionOutput{}, "", err
		}
		if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
			return environmentOptionOutput{}, "", cancelled
		}
	}
	return selected, name, nil
}

func (option environmentOptionOutput) selectionCount() int {
	if option.AvailableCount == nil {
		return 1
	}
	return *option.AvailableCount
}

func printEnvironmentMenu(out io.Writer, choices availableEnvironmentsOutput) error {
	if _, err := fmt.Fprintln(out, styles.RenderTitle("Available environments"), choices.ProjectID); err != nil {
		return err
	}
	var total int
	for _, option := range choices.Options {
		for range option.selectionCount() {
			total++
			if _, err := fmt.Fprintf(out, "  %d. %s (%s)\n", total, strings.TrimSpace(option.Family+" "+option.Size), option.OptionID); err != nil {
				return err
			}
		}
	}
	return nil
}
