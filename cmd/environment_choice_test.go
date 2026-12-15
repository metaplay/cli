/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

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

func TestReadEnvironmentCreation(t *testing.T) {
	for _, test := range []struct {
		input, wantID, wantCode string
	}{
		{"2\n Test East \nyes\n", "a", ""},
		{"3\nTest East\nY\n", "b", ""},
		{"3\nTest East\nn\n", "", "CANCELLED"},
		{"3\nTest East\n\n", "", "CANCELLED"},
		{"3\nTest East\n", "", "CANCELLED"},
		{"4\n", "", "OPTION_UNAVAILABLE"},
		{"\n", "", "CANCELLED"},
		{"1\n\n", "", "CANCELLED"},
	} {
		t.Run(test.input, func(t *testing.T) {
			var output strings.Builder
			option, name, err := readEnvironmentCreation(strings.NewReader(test.input), &output, creationChoiceStatus(t), "", "", false, true)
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
			for _, part := range []string{"1. development small", "2. development small", "3. development small", "Unavailable", "production large", "temporarily unavailable", `Create "Test East" in project bright-fox-runs (development small, option ` + test.wantID + `)?`} {
				if !strings.Contains(output.String(), part) {
					t.Errorf("missing %q in %s", part, output.String())
				}
			}
			if strings.Contains(output.String(), "billing") {
				t.Fatal("exposed billing details")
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
	option, name, err := chooseEnvironmentCreation(status, "b", "  Test East ", true, false)
	if err != nil || option.OptionID != "b" || name != "Test East" {
		t.Fatalf("got %+v %q %v", option, name, err)
	}
	for _, id := range []string{"c", "missing"} {
		_, _, err := chooseEnvironmentCreation(status, id, "Test East", true, false)
		requireCreationChoiceError(t, err, "OPTION_UNAVAILABLE")
	}
	for _, invalid := range []string{" ", "A", "A-", "--", "a\tb", "Test+East", strings.Repeat("x", 51), strings.Repeat("%", 8), "🚀🚀"} {
		_, _, err := chooseEnvironmentCreation(status, "a", invalid, true, false)
		requireCreationChoiceError(t, err, "INVALID_NAME")
	}
	_, _, err = chooseEnvironmentCreation(status, "a", "CAFE-west", true, false)
	requireCreationChoiceError(t, err, "NAME_CONFLICT")
	if !environmentNameMatches("QA & Test", "qa-and-test") || environmentNameMatches("QA_Test", "qa-test") {
		t.Error("incorrect name normalization")
	}
	status.CreateEnvironment.Available = false
	_, _, err = chooseEnvironmentCreation(status, "a", "Test East", true, false)
	requireCreationChoiceError(t, err, "OPTION_UNAVAILABLE")
}
