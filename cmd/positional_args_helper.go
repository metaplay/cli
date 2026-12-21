/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"fmt"
	"strings"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/rs/zerolog/log"
)

type PositionalArgSpec struct {
	Name        string  // Name of the argument (eg, ENVIRONMENT)
	Description string  // Description of the argument
	IsRequired  bool    // Is the argument required (or optional)?
	ValuePtr    *string // Pointer to the parsed value. \todo support more types?
}

type PositionalArgListSpec struct {
	Name        string    // Name of the argument (eg, ID)
	Description string    // Description of the argument
	ValuesPtr   *[]string // Pointer to the parsed values
}

type PositionalArgs struct {
	Specs                []PositionalArgSpec    // Array of arguments for the command
	RepeatedArg          *PositionalArgListSpec // Last argument, taking one or more values (if specified)
	ExtraArgsPtr         *[]string              // Pointer to extra args (if specified)
	ExtraArgsDescription string                 // Description of extra args (if any)
}

// panicIfRepeatedArg panics if a repeated argument is already specified: it takes all the
// remaining arguments, so it must be the last one.
func (args *PositionalArgs) panicIfRepeatedArg(name string) {
	if args.RepeatedArg != nil {
		log.Panic().Msgf("Argument '%s' specified after the repeated argument '%s'", name, args.RepeatedArg.Name)
	}
}

func (args *PositionalArgs) AddStringArgument(valuePtr *string, name string, description string) {
	args.panicIfRepeatedArg(name)
	// \todo check that no optionals are specified
	// Append to arg specs array.
	argSpec := PositionalArgSpec{
		Name:        name,
		Description: description,
		IsRequired:  true,
		ValuePtr:    valuePtr,
	}
	args.Specs = append(args.Specs, argSpec)
}

func (args *PositionalArgs) AddStringArgumentOpt(valuePtr *string, name string, description string) {
	args.panicIfRepeatedArg(name)
	// Append to arg specs array.
	argSpec := PositionalArgSpec{
		Name:        name,
		Description: description,
		IsRequired:  false,
		ValuePtr:    valuePtr,
	}
	args.Specs = append(args.Specs, argSpec)
}

func (args *PositionalArgs) SetExtraArgs(extraArgsPtr *[]string, description string) {
	if args.ExtraArgsPtr != nil {
		log.Panic().Msgf("Duplicate extra args specified: '%s'", description)
	}
	args.panicIfRepeatedArg("EXTRA_ARGS")

	args.ExtraArgsPtr = extraArgsPtr
	args.ExtraArgsDescription = description
}

// AddRepeatedStringArgument adds the last argument, which takes one or more values, eg,
// 'ID [ID ...]'.
func (args *PositionalArgs) AddRepeatedStringArgument(valuesPtr *[]string, name string, description string) {
	if args.RepeatedArg != nil || args.ExtraArgsPtr != nil {
		log.Panic().Msgf("Repeated argument '%s' specified with another repeated argument or extra args", name)
	}
	args.RepeatedArg = &PositionalArgListSpec{
		Name:        name,
		Description: description,
		ValuesPtr:   valuesPtr,
	}
}

func (args *PositionalArgs) GetHelpText() string {
	if len(args.Specs) == 0 && args.RepeatedArg == nil && args.ExtraArgsPtr == nil {
		return "No positional arguments are required for this command."
	}

	lines := []string{"Expected arguments:"}

	// Iterate through the Specs to generate help text for each argument
	for _, spec := range args.Specs {
		optionalText := ""
		if !spec.IsRequired {
			optionalText = " (optional)"
		}
		lines = append(lines, fmt.Sprintf("  - %s%s -- %s", spec.Name, optionalText, spec.Description))
	}

	if args.RepeatedArg != nil {
		lines = append(lines, fmt.Sprintf("  - %s [%s ...] -- %s", args.RepeatedArg.Name, args.RepeatedArg.Name, args.RepeatedArg.Description))
	}

	// Handle extra arguments if they are allowed
	if args.ExtraArgsPtr != nil {
		lines = append(lines, fmt.Sprintf("  - EXTRA_ARGS (optional) -- %s", args.ExtraArgsDescription))
	}

	return strings.Join(lines, "\n")
}

// ParseCommandLine stores argv into the positional arguments and the extra args.
// argsLenAtDash is the number of arguments before '--', as cobra's ArgsLenAtDash
// reports it, or -1 without '--'. In a command with extra args, as in kubectl,
// only the words after '--' are extra args, so 'deploy server ENV -- --set x=y'
// does not take '--set' as the image. Otherwise '--' only ends the flags, so a
// value starting with '-' can be passed as a positional argument.
func (args *PositionalArgs) ParseCommandLine(argv []string, argsLenAtDash int) error {
	words, extraArgs := argv, []string{}
	if args.ExtraArgsPtr != nil && argsLenAtDash >= 0 {
		dash := min(argsLenAtDash, len(argv))
		words, extraArgs = argv[:dash], argv[dash:]
	}

	// Parse all positional arguments.
	srcNdx := 0
	for _, argSpec := range args.Specs {
		// Check if the argument is provided.
		hasArg := len(words) > srcNdx
		if hasArg {
			// Store the argument.
			*argSpec.ValuePtr = words[srcNdx]
			srcNdx += 1
		} else {
			// If argument is required, error out.
			if argSpec.IsRequired {
				return clierrors.NewUsageErrorf("Missing required argument: %s", argSpec.Name).
					WithDetails(argSpec.Description)
			}
		}
	}

	if args.RepeatedArg != nil {
		if len(words) <= srcNdx {
			return clierrors.NewUsageErrorf("Missing required argument: %s", args.RepeatedArg.Name).
				WithDetails(args.RepeatedArg.Description)
		}
		*args.RepeatedArg.ValuesPtr = words[srcNdx:]
		srcNdx = len(words)
	}

	// Refuse words that no positional argument takes.
	if len(words) > srcNdx {
		err := clierrors.NewUsageErrorf("Unexpected extra arguments: %s", strings.Join(words[srcNdx:], ", "))
		if args.ExtraArgsPtr != nil {
			err = err.WithSuggestion("Pass extra arguments after '--', e.g., '-- " + strings.Join(words[srcNdx:], " ") + "'")
		}
		return err
	}

	if args.ExtraArgsPtr != nil {
		*args.ExtraArgsPtr = extraArgs
	}
	return nil
}

// BASE OPTS

type UsePositionalArgs struct {
	args PositionalArgs
}

func (o *UsePositionalArgs) Arguments() *PositionalArgs {
	return &o.args
}
