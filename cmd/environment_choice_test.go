/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/portalapi"
)

func creationChoiceStatus(t *testing.T) *portalapi.GetProjectEnvironmentStatusResponse {
	t.Helper()
	var status portalapi.GetProjectEnvironmentStatusResponse
	if err := json.Unmarshal([]byte(`{
 "projectId":"bright-fox-runs",
 "createEnvironment":{"available":true},
 "environments":[{"name":"Café West"}],
 "creationOptions":[
 {"optionId":"a","family":"development","size":"small","availableCount":2},
 {"optionId":"b","family":"development","size":"small","availableCount":null},
 {"optionId":"c","family":"production","size":"large","blockers":["billing-unavailable"]}
 ]
 }`), &status); err != nil {
		t.Fatal(err)
	}
	return &status
}

// fakeOptionPicker stands in for the list dialog. It picks the option at index,
// or cancels when there is none, and records what the dialog would show.
func fakeOptionPicker(index int, shown *[]string) environmentOptionPicker {
	return func(title string, options []environmentOptionOutput, item func(*environmentOptionOutput) (string, string)) (*environmentOptionOutput, error) {
		*shown = append(*shown, title)
		for i := range options {
			name, note := item(&options[i])
			*shown = append(*shown, name+" "+note)
		}
		if index < 0 || index >= len(options) {
			return nil, tui.ErrSelectionCanceled
		}
		return &options[index], nil
	}
}

func TestReadEnvironmentCreation(t *testing.T) {
	for _, test := range []struct {
		pick                    int
		input, wantID, wantCode string
	}{
		{0, " Test East \nyes\n", "a", ""},
		{1, "Test East\nY\n", "b", ""},
		{1, "Test East\nn\n", "", "CANCELLED"},
		{1, "Test East\n\n", "", "CANCELLED"},
		{1, "Test East\n", "", "CANCELLED"},
		// A refused name asks again instead of ending the command.
		{0, "A\nCAFE-west\nTest East\ny\n", "a", ""},
		// Closing the dialog without a choice cancels, as does an empty name.
		{-1, "Test East\ny\n", "", "CANCELLED"},
		{0, "\n", "", "CANCELLED"},
	} {
		t.Run(test.input, func(t *testing.T) {
			var output strings.Builder
			var shown []string
			option, name, err := readEnvironmentCreation(strings.NewReader(test.input), &output, fakeOptionPicker(test.pick, &shown), creationChoiceStatus(t), "Bright Fox", "", "", false, true)
			// Each option is one item. The two that share a label show their IDs.
			if !slices.Equal(shown, []string{"Select Environment Option", "development-small (2 available) option ID a", "development-small (unlimited) option ID b"}) {
				t.Errorf("dialog showed %q", shown)
			}
			if test.wantCode != "" {
				requireCreationChoiceError(t, err, test.wantCode)
				if option.OptionID != "" || name != "" {
					t.Fatal("returned a choice on error")
				}
				return
			}
			if err != nil || option.OptionID != test.wantID || name != "Test East" {
				t.Fatalf("got %+v %q %v", option, name, err)
			}
			// A terminal echoes the Enter key, so every prompt also follows a blank line.
			for _, part := range []string{"\nUnavailable\n", "production-large: ", "temporarily unavailable", " ✓ development-small (", "\nEnvironment name (Enter to cancel): ", "\n" + `Create "Test East" (development-small) in Bright Fox? [y/N] `} {
				if !strings.Contains(output.String(), part) {
					t.Errorf("missing %q in %s", part, output.String())
				}
			}
			if strings.Contains(output.String(), "billing") {
				t.Fatal("exposed billing details")
			}
			if strings.Contains(test.input, "CAFE") && (!strings.Contains(output.String(), "Use a name of 2–50 characters") || !strings.Contains(output.String(), `named "Café West" already exists`)) {
				t.Errorf("no guidance after a refused name in %s", output.String())
			}
		})
	}
}

func requireCreationChoiceError(t *testing.T, err error, code string) {
	t.Helper()
	var selection *environmentSelectionError
	if !errors.As(err, &selection) || selection.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

func TestChooseEnvironmentCreation(t *testing.T) {
	status := creationChoiceStatus(t)
	option, name, err := chooseEnvironmentCreation(status, "", "b", "  Test East ", true, false)
	if err != nil || option.OptionID != "b" || name != "Test East" {
		t.Fatalf("got %+v %q %v", option, name, err)
	}
	// A label shared by two options needs the exact ID. A unique label is enough.
	_, _, err = chooseEnvironmentCreation(status, "", "development-small", "Test East", true, false)
	requireCreationChoiceError(t, err, "AMBIGUOUS_OPTION")
	if selection, _ := errors.AsType[*environmentSelectionError](err); !slices.Equal(selection.Choices, []string{"a", "b"}) {
		t.Fatalf("ambiguous choices %v", selection.Choices)
	}
	unique := availableEnvironmentsOutput{Options: []environmentOptionOutput{newEnvironmentOption("x", "development", "small", nil), newEnvironmentOption("y", "development", "mini", nil)}}
	if picked, err := selectEnvironmentOption(unique, "Development-Mini"); err != nil || picked.OptionID != "y" {
		t.Fatalf("got %+v %v", picked, err)
	}
	// A label wins over an option whose ID spells the same text.
	shadowed := availableEnvironmentsOutput{Options: []environmentOptionOutput{newEnvironmentOption("development-mini", "development", "large", nil), newEnvironmentOption("y", "development", "mini", nil)}}
	if picked, err := selectEnvironmentOption(shadowed, "development-mini"); err != nil || picked.OptionID != "y" {
		t.Fatalf("got %+v %v", picked, err)
	}
	for _, id := range []string{"c", "missing"} {
		_, _, err := chooseEnvironmentCreation(status, "", id, "Test East", true, false)
		requireCreationChoiceError(t, err, "OPTION_UNAVAILABLE")
	}
	for _, invalid := range []string{" ", "A", "A-", "--", "a\tb", "Test+East", strings.Repeat("x", 51), strings.Repeat("%", 8), "🚀🚀"} {
		_, _, err := chooseEnvironmentCreation(status, "", "a", invalid, true, false)
		requireCreationChoiceError(t, err, "INVALID_NAME")
	}
	_, _, err = chooseEnvironmentCreation(status, "", "a", "CAFE-west", true, false)
	requireCreationChoiceError(t, err, "NAME_CONFLICT")
	if !environmentNameMatches("QA & Test", "qa-and-test") || environmentNameMatches("QA_Test", "qa-test") {
		t.Error("incorrect name normalization")
	}
	status.CreateEnvironment.Available = false
	_, _, err = chooseEnvironmentCreation(status, "", "a", "Test East", true, false)
	requireCreationChoiceError(t, err, "OPTION_UNAVAILABLE")
}
