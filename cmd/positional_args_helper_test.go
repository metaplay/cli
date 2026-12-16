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

// Without extra args, '--' only ends the flags: the words after it still fill
// positional arguments, so a value starting with '-' can be passed.
func TestParseCommandLine_DashWithoutExtraArgs(t *testing.T) {
	var pattern string
	args := &PositionalArgs{}
	args.AddStringArgument(&pattern, "PATTERN", "")

	if err := args.ParseCommandLine([]string{"--set-string"}, 0); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pattern != "--set-string" {
		t.Errorf("PATTERN = %q, want \"--set-string\"", pattern)
	}
}

// testDeployLikeOpts has the arguments of 'deploy server' and a --build flag.
type testDeployLikeOpts struct {
	UsePositionalArgs

	argEnvironment string
	argImage       string
	extraArgs      []string
	flagBuild      bool
}

func (o *testDeployLikeOpts) Prepare(cmd *cobra.Command, args []string) error { return nil }
func (o *testDeployLikeOpts) Run(cmd *cobra.Command) error                    { return nil }

// runCommand passes where cobra found '--' to ParseCommandLine, so the words
// after it go to the extra args rather than to an empty positional argument.
// Cobra removes '--' itself, so only runCommand can tell where it was.
func TestRunCommand_DashStartsExtraArgs(t *testing.T) {
	o := &testDeployLikeOpts{}
	args := o.Arguments()
	args.AddStringArgumentOpt(&o.argEnvironment, "ENVIRONMENT", "")
	args.AddStringArgumentOpt(&o.argImage, "IMAGE", "")
	args.SetExtraArgs(&o.extraArgs, "")

	// A fresh command: cobra keeps ArgsLenAtDash from an earlier Execute.
	cmd := &cobra.Command{Use: "server", Run: runCommand(o)}
	cmd.Flags().BoolVar(&o.flagBuild, "build", false, "")
	cmd.SetArgs([]string{"nimbly", "--build", "--", "--set", "a=b"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}

	if o.argEnvironment != "nimbly" || o.argImage != "" {
		t.Errorf("ENVIRONMENT, IMAGE = %q, %q, want \"nimbly\", \"\"", o.argEnvironment, o.argImage)
	}
	if !slices.Equal(o.extraArgs, []string{"--set", "a=b"}) {
		t.Errorf("extra args = %q, want [--set a=b]", o.extraArgs)
	}
	if !o.flagBuild {
		t.Error("--build before '--' was not parsed as a flag")
	}
}
