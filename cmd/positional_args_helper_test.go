/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"slices"
	"testing"

	"github.com/spf13/cobra"

	clierrors "github.com/metaplay/cli/internal/errors"
)

// testPositionalArgs is the shape of 'deploy server': two optional positional
// arguments and extra args.
func testPositionalArgs() (*PositionalArgs, *string, *string, *[]string) {
	var environment, image string
	var extraArgs []string
	args := &PositionalArgs{}
	args.AddStringArgumentOpt(&environment, "ENVIRONMENT", "")
	args.AddStringArgumentOpt(&image, "IMAGE", "")
	args.SetExtraArgs(&extraArgs, "")
	return args, &environment, &image, &extraArgs
}

// Only the arguments before '--' fill positional arguments. Everything else,
// including words before '--' that no positional argument takes, is extra args.
func TestParseCommandLine_DashEndsPositionalArgs(t *testing.T) {
	for _, tc := range []struct {
		name          string
		argv          []string
		argsLenAtDash int
		wantEnv       string
		wantImage     string
		wantExtraArgs []string
	}{
		{"no dash", []string{"nimbly", "mygame:1"}, -1, "nimbly", "mygame:1", []string{}},
		{"no dash, extra words", []string{"nimbly", "mygame:1", "x"}, -1, "nimbly", "mygame:1", []string{"x"}},
		{"dash after all positionals", []string{"nimbly", "mygame:1", "--set", "a=b"}, 2, "nimbly", "mygame:1", []string{"--set", "a=b"}},
		{"dash leaves image empty", []string{"nimbly", "--set", "a=b"}, 1, "nimbly", "", []string{"--set", "a=b"}},
		{"dash first", []string{"--set", "a=b"}, 0, "", "", []string{"--set", "a=b"}},
		{"words before dash beyond positionals", []string{"nimbly", "mygame:1", "x", "--set", "a=b"}, 3, "nimbly", "mygame:1", []string{"x", "--set", "a=b"}},
		{"dash with nothing after", []string{"nimbly"}, 1, "nimbly", "", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, environment, image, extraArgs := testPositionalArgs()
			if err := args.ParseCommandLine(tc.argv, tc.argsLenAtDash); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if *environment != tc.wantEnv || *image != tc.wantImage {
				t.Errorf("ENVIRONMENT, IMAGE = %q, %q, want %q, %q", *environment, *image, tc.wantEnv, tc.wantImage)
			}
			if !slices.Equal(*extraArgs, tc.wantExtraArgs) {
				t.Errorf("extra args = %q, want %q", *extraArgs, tc.wantExtraArgs)
			}
		})
	}
}

// A required positional argument is not taken from after '--'.
func TestParseCommandLine_RequiredArgumentNotTakenFromAfterDash(t *testing.T) {
	var name string
	var extraArgs []string
	args := &PositionalArgs{}
	args.AddStringArgument(&name, "NAME", "")
	args.SetExtraArgs(&extraArgs, "")

	err := args.ParseCommandLine([]string{"--set", "a=b"}, 0)
	if !clierrors.IsUsageError(err) {
		t.Fatalf("want a usage error for the missing NAME, got %v", err)
	}
}

// Cobra removes '--' from the arguments it passes on, and ArgsLenAtDash tells
// where it was: what runCommand hands to ParseCommandLine.
func TestParseCommandLine_WithCobraDash(t *testing.T) {
	args, environment, image, extraArgs := testPositionalArgs()
	var parseErr error
	cmd := &cobra.Command{
		Use: "server",
		Run: func(cmd *cobra.Command, argv []string) {
			parseErr = args.ParseCommandLine(argv, cmd.ArgsLenAtDash())
		},
	}
	var build bool
	cmd.Flags().BoolVar(&build, "build", false, "")
	cmd.SetArgs([]string{"nimbly", "--build", "--", "--set", "a=b"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if parseErr != nil {
		t.Fatalf("parse: %v", parseErr)
	}
	if *environment != "nimbly" || *image != "" {
		t.Errorf("ENVIRONMENT, IMAGE = %q, %q, want \"nimbly\", \"\"", *environment, *image)
	}
	if !slices.Equal(*extraArgs, []string{"--set", "a=b"}) {
		t.Errorf("extra args = %q, want [--set a=b]", *extraArgs)
	}
	if !build {
		t.Error("--build before '--' was not parsed as a flag")
	}
}
