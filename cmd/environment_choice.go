/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/names"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
)

// Environment IDs are generated independently of the display name.
func environmentNameMatches(requestedName, existingName string) bool {
	key := names.Slug(requestedName)
	return key != "" && key == names.Slug(existingName)
}

const invalidEnvironmentNameMessage = "Use a name of 2–50 characters. Letters, numbers, spaces and hyphens between words always work."

func checkEnvironmentName(status *portalapi.GetProjectEnvironmentStatusResponse, name string) error {
	if !names.ValidEnvironment(name) {
		return &environmentSelectionError{Code: "INVALID_NAME", Message: invalidEnvironmentNameMessage}
	}
	for _, env := range status.Environments {
		if environmentNameMatches(name, env.Name) {
			return &environmentSelectionError{Code: "NAME_CONFLICT", Message: fmt.Sprintf("An environment named %q already exists in this project. Choose another name.", env.Name)}
		}
	}
	return nil
}

func chooseEnvironmentCreation(status *portalapi.GetProjectEnvironmentStatusResponse, projectName, option, name string, yes, interactive bool) (environmentOptionOutput, string, error) {
	return readEnvironmentCreation(os.Stdin, os.Stderr, tui.ChooseFromListDialog[environmentOptionOutput], status, projectName, option, name, yes, interactive)
}

// An environmentOptionPicker shows the list dialog that also selects the
// organization and the project. Each item has a name and a muted description.
type environmentOptionPicker func(title string, options []environmentOptionOutput, item func(*environmentOptionOutput) (string, string)) (*environmentOptionOutput, error)

// selectEnvironmentOption resolves the value of --option. People pass a label
// such as development-small. An exact option ID tells apart two options that
// share a label.
func selectEnvironmentOption(choices availableEnvironmentsOutput, value string) (environmentOptionOutput, error) {
	// A label names what people asked for, so it wins over an option whose
	// ID happens to spell the same text.
	var labeled []environmentOptionOutput
	for _, option := range choices.Options {
		if strings.EqualFold(option.Option, strings.TrimSpace(value)) {
			labeled = append(labeled, option)
		}
	}
	switch len(labeled) {
	case 0:
		for _, option := range choices.Options {
			if option.OptionID == value {
				return option, nil
			}
		}
		return environmentOptionOutput{}, unavailableEnvironmentOption(value)
	case 1:
		return labeled[0], nil
	}
	ambiguous := &environmentSelectionError{
		Code: "AMBIGUOUS_OPTION", Message: fmt.Sprintf("Several options are labeled %s.", labeled[0].Option),
		NextStep: "Pass one of the option IDs above to --option.",
	}
	for _, option := range labeled {
		ambiguous.Choices = append(ambiguous.Choices, option.OptionID)
		ambiguous.Labels = append(ambiguous.Labels, option.OptionID)
	}
	return environmentOptionOutput{}, ambiguous
}

func unavailableEnvironmentOption(value string) *environmentSelectionError {
	return &environmentSelectionError{Code: "OPTION_UNAVAILABLE", Message: fmt.Sprintf("No available option matches %q.", value)}
}

func readEnvironmentCreation(in io.Reader, out io.Writer, pick environmentOptionPicker, status *portalapi.GetProjectEnvironmentStatusResponse, projectName, optionValue, name string, yes, interactive bool) (environmentOptionOutput, string, error) {
	none := environmentOptionOutput{}
	if !interactive && (optionValue == "" || name == "" || !yes) {
		return none, "", clierrors.NewUsageError("Outside a terminal, specify --option, --name and --yes")
	}
	choices := availableEnvironmentChoices(status)
	cancelled := &environmentSelectionError{Code: "CANCELLED", Message: "Environment creation canceled."}
	scanner := bufio.NewScanner(in)
	// A blank line sets each step apart. The answer follows the prompt on the same line.
	ask := func(prompt string) (string, error) {
		if _, err := fmt.Fprint(out, "\n"+styles.RenderPrompt(prompt)+" "); err != nil {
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

	var selected environmentOptionOutput
	if optionValue != "" {
		var err error
		if selected, err = selectEnvironmentOption(choices, optionValue); err != nil {
			return none, "", err
		}
	} else {
		// Say what cannot be created before asking about the rest.
		var unavailable strings.Builder
		writeUnavailableEnvironments(&unavailable, choices)
		if _, err := io.WriteString(out, unavailable.String()); err != nil {
			return none, "", err
		}
		if len(choices.Options) == 0 {
			return none, "", &environmentSelectionError{Code: "OPTION_UNAVAILABLE", Message: "Nothing can be created in this project right now."}
		}
		repeated := ambiguousEnvironmentLabels(choices.Options)
		describe := func(option *environmentOptionOutput) (string, string) {
			note := "(unlimited)"
			if option.AvailableCount != nil {
				note = fmt.Sprintf("(%d available)", *option.AvailableCount)
			}
			// An option ID appears only where two options share a label.
			if repeated[option.Option] {
				note += " option ID " + option.OptionID
			}
			return option.Option, note
		}
		picked, err := pick("Select Environment Option", choices.Options, describe)
		if errors.Is(err, tui.ErrSelectionCanceled) {
			return none, "", cancelled
		}
		if err != nil {
			return none, "", err
		}
		selected = *picked
		label, note := describe(picked)
		if _, err := fmt.Fprintf(out, " %s %s %s\n", styles.RenderSuccess("✓"), label, styles.RenderMuted(note)); err != nil {
			return none, "", err
		}
	}

	if name != "" {
		name = strings.TrimSpace(name)
		if err := checkEnvironmentName(status, name); err != nil {
			return none, "", err
		}
	}
	for name == "" {
		answer, err := ask("Environment name (Enter to cancel):")
		if err != nil {
			return none, "", err
		}
		if answer == "" {
			return none, "", cancelled
		}
		// Ask again after a name the portal would refuse.
		if refusal := checkEnvironmentName(status, answer); refusal != nil {
			if _, err := fmt.Fprintln(out, "  "+refusal.Error()); err != nil {
				return none, "", err
			}
			continue
		}
		name = answer
	}

	if !yes {
		answer, err := ask(fmt.Sprintf("Create %q (%s) in %s? [y/N]", name, selected.Option, cmp.Or(projectName, status.ProjectId)))
		if err != nil {
			return none, "", err
		}
		if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
			return none, "", cancelled
		}
	}
	return selected, name, nil
}
