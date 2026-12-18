/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	stdlog "log"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"unicode"

	"github.com/mattn/go-isatty"
	"github.com/metaplay/cli/internal/envutil"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/interrupt"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/internal/version"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/helmutil"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Logger to stderr (for out-of-band information to not mess up JSON outputs and such).
var stderrLogger zerolog.Logger

var flagProjectConfigPath string // Path to Metaplay project (--project or -p).
var flagVerbose bool             // Verbose logging with (--verbose or -v).
var flagColorMode string         // Color usage mode for output (yes, no, auto).
var skipAppVersionCheck bool     // Skip check for a new version of the CLI (--skip-version-check)

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Use:   "metaplay",
	Short: "Metaplay CLI for development, deployment, and operations",
	Long: renderLong(nil, `
		Metaplay CLI for development, deployment, and operations.

		Coding agents: run 'metaplay skills try' before working on a Metaplay
		project. It lists the Metaplay skills and how to load each one.
	`),
	SilenceErrors: true, // We handle errors ourselves in Execute()
	Example: renderExample(`
		# Initialize a new Metaplay project in an existing Unity project
		MyGame$ metaplay init project

		# Run your game server locally for development
		MyGame$ metaplay dev server

		# Manually deploy your game server to a cloud environment
		MyGame$ metaplay build image
		MyGame$ metaplay deploy server

		# View server logs in a cloud environment
		MyGame$ metaplay debug logs
	`),
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		// Determine if colors can be used
		hasTerminal := isatty.IsTerminal(os.Stdout.Fd()) || isatty.IsCygwinTerminal(os.Stdout.Fd())

		// Determine whether to use colors.
		useColors, err := resolveUseColors()
		if err != nil {
			// Honor the command's error format even for invalid global flags.
			err = cmd.FlagErrorFunc()(cmd, err)
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			os.Exit(2)
		}
		styles.SetColorEnabled(useColors)

		// Resolve whether using verbose mode
		isVerbose := isTruthy(os.Getenv("METAPLAYCLI_VERBOSE")) || flagVerbose

		// Initialize zerolog
		initLogger(useColors, isVerbose)

		// Helm logs some warnings through the global slog logger, whose default
		// handler writes straight to stderr, garbling the interactive output.
		// Send them to the debug log instead. SetDefault also routes the standard
		// 'log' package through the handler, so restore its stderr output to keep
		// other libraries' log messages visible, as before.
		slog.SetDefault(slog.New(helmutil.NewDebugLogHandler()))
		stdlog.SetOutput(os.Stderr)
		stdlog.SetFlags(stdlog.LstdFlags)

		// Check for common CI environment variables
		isCI := envutil.IsCI()

		// Determine if the CLI is running in interactive mode:
		// - Interactive mode requires a terminal
		// - Being in CI disabled interactive mode
		// - Verbose mode disables interactive mode
		isInteractive := true
		modeStr := "interactive mode"
		if !hasTerminal {
			modeStr = "non-interactive mode (no terminal)"
			isInteractive = false
		} else if isVerbose {
			modeStr = "non-interactive mode (verbose)"
			isInteractive = false
		} else if isCI {
			modeStr = "non-interactive mode (CI detected)"
			isInteractive = false
		}

		tui.SetInteractiveMode(isInteractive)

		// Silence the boilerplate for commands where it makes no sense.
		parentCmd := cmd.Parent()
		isCompletion := parentCmd != nil && parentCmd.Name() == "completion"
		isExecCredential := cmd.Name() == "kubernetes-execcredential"
		if isCompletion || isExecCredential {
			return
		}

		// Show CLI version & whether in interactive mode
		stderrLogger.Info().Msgf(styles.RenderMuted("Metaplay CLI %s, %s"), version.AppVersion, modeStr)

		// Log about non-default portal being used. Trailing slashes are trimmed before
		// comparing, because reading 'https://portal.metaplay.dev/' as an override
		// would silence the warning below for the one case that needs it.
		isDefaultPortal := strings.TrimRight(common.PortalBaseURL, "/") == strings.TrimRight(common.DefaultPortalBaseURL, "/")
		if !isDefaultPortal {
			stderrLogger.Info().Msgf(styles.RenderMuted("Portal base URL: %s"), common.PortalBaseURL)
		}

		// Log about which auth provider the session will come from. Only one direction
		// warns. A provider file with the default portal has no valid use: the portal
		// rejects another platform's tokens, so the command is about to send one to a
		// service that is not its audience.
		//
		// The reverse is a supported setup — a local portal in front of Metaplay Auth,
		// which pkg/common/config.go documents — so it is muted like the portal line
		// above. Warning on it taught developers to ignore the direction that is real.
		//
		// It says *default* provider because that is all the variables determine. An
		// environment naming its own authProvider uses that instead, and nothing here
		// can know.
		if authProviderFile := os.Getenv(auth.AuthProviderFileEnvVar); authProviderFile != "" {
			stderrLogger.Info().Msgf(styles.RenderMuted("Auth provider file: %s"), authProviderFile)
			if isDefaultPortal {
				stderrLogger.Warn().Msgf("%s Auth provider file is set, but the portal is still %s; set %s to the matching platform's portal",
					styles.RenderWarning("⚠️"), common.DefaultPortalBaseURL, common.PortalBaseURLEnvVar)
			}
		} else if !isDefaultPortal {
			stderrLogger.Info().Msgf(styles.RenderMuted("Default auth provider: Metaplay Auth (set %s to sign in to another platform)"),
				auth.AuthProviderFileEnvVar)
		}

		// Check for new CLI version available.
		isUpdateCliCmd := parentCmd != nil && parentCmd.Name() == "update" && cmd.Use == "cli"
		if !skipAppVersionCheck && !isUpdateCliCmd {
			version.CheckVersion(cmd.Context(), &stderrLogger)
		}
	},
}

// ExecuteContext adds all child commands to the root command and sets flags appropriately.
// It accepts a context for cancellation support: main cancels it on Ctrl+C, SIGINT and SIGTERM.
// This is called by main.main(). It only needs to happen once to the rootCmd.
func ExecuteContext(ctx context.Context) {
	if err := checkUnknownSubcommand(rootCmd, os.Args[1:]); err != nil {
		displayCobraError(err)
		os.Exit(2)
	}

	err := rootCmd.ExecuteContext(ctx)
	if err != nil {
		// Handle Cobra errors (unknown flags, missing arguments, etc.)
		// Usage was already shown by Cobra, now show formatted error at the end
		displayCobraError(err)
		os.Exit(2)
	}
}

// checkUnknownSubcommand returns an error if args invoke an unknown subcommand of a command
// group, eg, 'metaplay auth foo'.
func checkUnknownSubcommand(root *cobra.Command, args []string) error {
	cmd, rest, err := root.Find(args)
	if err != nil || cmd == root || cmd.Runnable() || !cmd.HasSubCommands() {
		return nil
	}

	// Parse the flags to separate them from positional args. Cobra parses them again on execute.
	// On an unknown flag, parsing stops, but the positional args before it are still available. The flag
	// is likely meant for the unknown subcommand, so report the subcommand instead of the flag.
	if err := cmd.ParseFlags(rest); errors.Is(err, pflag.ErrHelp) {
		return nil // Let Cobra show the help
	}
	posArgs := cmd.Flags().Args() // If empty, Cobra reports any flag errors
	if len(posArgs) == 0 {
		return nil
	}

	msg := fmt.Sprintf("unknown command %q for %q", posArgs[0], cmd.CommandPath())
	if cmd.SuggestionsMinimumDistance <= 0 {
		cmd.SuggestionsMinimumDistance = 2 // Same default as Cobra uses for the root command
	}
	if suggestions := cmd.SuggestionsFor(posArgs[0]); len(suggestions) > 0 {
		msg += "\n\nDid you mean this?\n\t" + strings.Join(suggestions, "\n\t")
	}
	return errors.New(msg)
}

// displayCobraError formats Cobra's built-in errors (flag parsing, unknown commands, etc.)
// This uses fmt.Fprintln directly instead of stderrLogger because Cobra errors can occur
// before PersistentPreRun has initialized the logger (e.g., completely malformed commands).
func displayCobraError(err error) {
	// Add empty line for separation from usage text, then styled error
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, styles.RenderError(fmt.Sprintf("Error: %v", err)))
}

func init() {
	// Register global flags.
	flags := rootCmd.PersistentFlags()
	flags.BoolVarP(&flagVerbose, "verbose", "v", false, "Enable verbose logging, useful for troubleshooting [env: METAPLAYCLI_VERBOSE]")
	flags.StringVarP(&flagProjectConfigPath, "project", "p", "", "Path to the to project directory (where metaplay-project.yaml is located)")
	flags.BoolVar(&skipAppVersionCheck, "skip-version-check", false, "Skip the check for a new CLI version being available")
	flags.StringVar(&flagColorMode, "color", "auto", "Should the output be colored (yes/no/auto)? [env: METAPLAYCLI_COLOR]")

	// Configure --version response.
	rootCmd.Version = version.AppVersion
	rootCmd.SetVersionTemplate("{{.Version}}\n")

	// Add command groups to root.
	coreGroup := &cobra.Group{
		ID:    "core",
		Title: "Core workflows:",
	}
	projectGroup := &cobra.Group{
		ID:    "project",
		Title: "Manage project:",
	}
	manageGroup := &cobra.Group{
		ID:    "manage",
		Title: "Manage resources:",
	}
	otherGroup := &cobra.Group{
		ID:    "other",
		Title: "Other:",
	}
	rootCmd.AddGroup(coreGroup, projectGroup, manageGroup, otherGroup)

	// Core workflows:
	buildCmd.GroupID = "core"
	debugCmd.GroupID = "core"
	deployCmd.GroupID = "core"
	devCmd.GroupID = "core"
	testCmd.GroupID = "core"

	// Manage project:
	initCmd.GroupID = "project"
	updateCmd.GroupID = "project"

	// Manage resources:
	databaseCmd.GroupID = "manage"
	gameConfigCmd.GroupID = "manage"
	getCmd.GroupID = "manage"
	imageCmd.GroupID = "manage"
	localizationCmd.GroupID = "manage"
	secretsCmd.GroupID = "manage"
	removeCmd.GroupID = "manage"

	// Other:
	authCmd.GroupID = "other"
	versionCmd.GroupID = "other"
	rootCmd.SetHelpCommandGroupID("other")
	rootCmd.SetCompletionCommandGroupID("other")

	// Initialize colored help templates
	initColoredHelpTemplates(rootCmd)
}

// Customer version of zerolog's ConsoleWriter that writes out the full
// line with a color dependent on the log level. Intended for the default
// CLI non-decorated output mode.
type coloredLineConsoleWriter struct {
	Out       *os.File
	UseColors bool
}

func (w *coloredLineConsoleWriter) Write(p []byte) (n int, err error) {
	var event map[string]any
	if err := json.Unmarshal(p, &event); err != nil {
		return 0, err
	}

	// Extract fields
	level, _ := event["level"].(string)
	message, _ := event["message"].(string)

	// Determine color based on level
	var color = ""
	switch level {
	case "trace":
		// color = "\033[95m" // Bright Magenta
	case "debug":
		// color = "\033[94m" // Bright Blue
	case "info":
		// color = "" // Default color
	case "warn":
		color = "\033[93m" // Bright Yellow
	case "error":
		color = "\033[91m" // Bright Red
	case "fatal":
		color = "\033[35m" // Magenta
	case "panic":
		color = "\033[31;1m" // Bold Red
	default:
		// color = "\033[37m" // Bright White (default)
	}

	// Build the line
	var buf bytes.Buffer
	if w.UseColors && color != "" {
		buf.WriteString(color)
	}
	buf.WriteString(message)
	if w.UseColors {
		buf.WriteString("\033[0m") // Reset color
	}
	buf.WriteString("\n")

	// Write to the output
	return w.Out.Write(buf.Bytes())
}

// Initialize zerolog:
// In verbose mode, the output includes timestamps and log levels.
// In non-verbose mode, the output is plain-text only, so its compatible with
// piping to `jq` and other tools. Colors are auto-detected based on the TTY used.
func initLogger(useColors, isVerbose bool) {
	if isVerbose {
		// Verbose logging: Debug level with timestamps and log level included
		zerolog.SetGlobalLevel(zerolog.DebugLevel)
		zerolog.TimeFieldFormat = "2006-01-02 15:04:05.000"
		stdoutWriter := zerolog.ConsoleWriter{
			Out:        os.Stdout,
			NoColor:    !useColors,
			TimeFormat: "2006-01-02 15:04:05.000",
		}
		log.Logger = zerolog.New(stdoutWriter).With().Timestamp().Logger()

		stderrWriter := zerolog.ConsoleWriter{
			Out:        os.Stderr,
			NoColor:    !useColors,
			TimeFormat: "2006-01-02 15:04:05.000",
		}
		stderrLogger = zerolog.New(stderrWriter).With().Timestamp().Logger()
	} else {
		// Non-verbose logging: Info level with no decorations
		zerolog.SetGlobalLevel(zerolog.InfoLevel)

		// Custom console stdoutWriter with colored lines
		stdoutWriter := &coloredLineConsoleWriter{
			Out:       os.Stdout,
			UseColors: useColors,
		}
		log.Logger = zerolog.New(stdoutWriter).With().Logger()

		// Custom console stderrWriter with colored lines
		stderrWriter := &coloredLineConsoleWriter{
			Out:       os.Stderr,
			UseColors: useColors,
		}
		stderrLogger = zerolog.New(stderrWriter).With().Logger()
	}
}

// Base interface for a options-based command. Take a look at any of the
// structs implementing commands to see how this should be used.
type CommandOptions interface {
	Prepare(cmd *cobra.Command, args []string) error
	Run(cmd *cobra.Command) error
}

// Get the UsePositionalArgs for the given command
func getUsePositionalArgs(opts CommandOptions) (UsePositionalArgs, bool) {
	// Use reflection to access the embedded UsePositionalArgs (to parse PositionalArgs)
	v := reflect.ValueOf(opts)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	field := v.FieldByName("UsePositionalArgs")
	if field.IsValid() {
		baseOpts, hasBase := field.Interface().(UsePositionalArgs)
		if hasBase {
			return baseOpts, true
		} else {
			return UsePositionalArgs{}, false
		}
	} else {
		return UsePositionalArgs{}, false
	}
}

// Create a Cobra.Run compatible runner function for a command implementing
// CommandOptions.
func runCommand(opts CommandOptions) func(cmd *cobra.Command, args []string) {
	return func(cmd *cobra.Command, args []string) {
		posArgs, hasPosArgs := getUsePositionalArgs(opts)
		if hasPosArgs {
			err := posArgs.Arguments().ParseCommandLine(args, cmd.ArgsLenAtDash())
			if err != nil {
				// Add usage suggestion to the error
				cliErr, ok := clierrors.AsCLIError(err)
				if ok && cliErr.Suggestion == "" {
					cliErr.Suggestion = fmt.Sprintf("Run '%s --help' for usage details", cmd.CommandPath())
				}
				stderrLogger.Info().Msgf("%s", cmd.UsageString())
				displayError(err)
				os.Exit(clierrors.GetExitCode(err))
			}
		}
		// \todo implement me: when no UsePositionalArgs, expect no args provided

		// Prepare the command.
		err := opts.Prepare(cmd, args)
		if err != nil {
			if wasInterrupted(cmd, err) {
				exitInterrupted()
			}
			// Show usage help for Prepare errors that are either explicit usage errors
			// or plain Go errors (which are assumed to be usage errors since Prepare
			// validates arguments). CLIErrors with ExitRuntime skip usage text.
			if clierrors.IsUsageError(err) || !isCLIError(err) {
				stderrLogger.Info().Msgf("%s", cmd.UsageString())
			}
			displayError(err)
			os.Exit(clierrors.GetExitCode(err))
		}

		// Run the command.
		err = opts.Run(cmd)
		if err != nil {
			displayUnreportedTaskFailures(err)
			if wasInterrupted(cmd, err) {
				exitInterrupted()
			}
			// Only show usage for explicit usage errors from Run()
			if clierrors.IsUsageError(err) {
				stderrLogger.Info().Msgf("%s", cmd.UsageString())
			}
			displayError(err)
			os.Exit(clierrors.GetExitCode(err))
		}
	}
}

// wasInterrupted reports whether the error is a side-effect of the user
// interrupting the CLI (Ctrl+C / SIGTERM). When true, callers should exit
// silently with interrupt.ExitCode rather than printing the error — a
// signal-killed child can otherwise surface as a misleading message (e.g.
// `exec.Command("pnpm", "--version").Run()` failing during interrupt looks
// identical to "pnpm not installed").
//
// We check three signals in order of specificity:
//  1. the root context was canceled: main cancels it on Ctrl+C, SIGINT and SIGTERM;
//  2. the error chain itself carries context.Canceled (e.g. an interactive prompt);
//  3. a SignaledError from execChildInteractive (defensive — covers the case
//     where a forwarded signal killed the child but didn't reach our context).
func wasInterrupted(cmd *cobra.Command, err error) bool {
	if errors.Is(cmd.Context().Err(), context.Canceled) {
		return true
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	if _, ok := errors.AsType[*SignaledError](err); ok {
		return true
	}
	return false
}

// exitInterrupted prints a clean trailing acknowledgement and exits with
// interrupt.ExitCode. The trailing line gives the user closure after
// subprocess output — e.g. docker prints
// "ERROR: failed to build: failed to solve: Canceled: context canceled"
// on its way out and that shouldn't be the last thing the user sees.
//
// We write directly to os.Stderr rather than through stderrLogger so
// verbose mode doesn't decorate the trailing line with timestamp and
// level prefixes.
func exitInterrupted() {
	fmt.Fprintln(os.Stderr)
	fmt.Fprintln(os.Stderr, styles.RenderMuted("Canceled."))
	os.Exit(interrupt.ExitCode)
}

// displayUnreportedTaskFailures shows the task failures that the command's error does not cover:
// see tui.TasksError. They are shown also when the command was interrupted, which is otherwise
// reported only as "Canceled.".
func displayUnreportedTaskFailures(err error) {
	if tasksErr, ok := errors.AsType[*tui.TasksError](err); ok {
		for _, unreported := range tasksErr.Unreported {
			displayError(unreported)
		}
	}
}

// isCLIError checks if the error is a CLIError type.
func isCLIError(err error) bool {
	_, ok := clierrors.AsCLIError(err)
	return ok
}

// displayError formats and displays an error to the user.
// CLIError instances get special formatting with suggestions and details.
// Regular errors are displayed with a simple "Error:" prefix.
func displayError(err error) {
	cliErr, ok := clierrors.AsCLIError(err)
	if ok {
		// Display the main error message, with underlying cause on the same line if present
		if cliErr.Cause != nil {
			stderrLogger.Error().Msgf("Error: %s %s", cliErr.Message, styles.RenderMuted(fmt.Sprintf("(%v)", cliErr.Cause)))
		} else {
			stderrLogger.Error().Msgf("Error: %s", cliErr.Message)
		}

		// Display any detail bullet points
		for _, detail := range cliErr.Details {
			stderrLogger.Info().Msgf("  %s %s", styles.RenderMuted("-"), detail)
		}

		// Display the suggestion with empty line before and styled "Suggest:" prefix
		if cliErr.Suggestion != "" {
			stderrLogger.Info().Msg("")
			stderrLogger.Info().Msgf("%s %s", styles.RenderPrompt("Hint:"), cliErr.Suggestion)
		}
	} else {
		// Fallback for plain Go errors
		stderrLogger.Error().Msgf("Error: %v", err)
	}
}

// Trim the indentation from the beginning of each line in the string.
// To be used with the multiline `Long` and `Example` of the Cobra commands.
func trimIndent(str string, indent int) string {
	// 1. Split into lines.
	lines := strings.Split(str, "\n")

	// 2. For lines consisting of only whitespace, remove the whitespace (but leave the empty line).
	for i, line := range lines {
		if len(strings.TrimSpace(line)) == 0 {
			lines[i] = ""
		}
	}

	// 3. Remove any fully empty lines from beginning and end.
	start := 0
	for start < len(lines) && lines[start] == "" {
		start++
	}
	end := len(lines) - 1
	for end >= start && lines[end] == "" {
		end--
	}

	// If all lines were empty or whitespace
	if start > end {
		return ""
	}
	lines = lines[start : end+1]

	// 4. Find the minimum leading whitespace among non-empty lines.
	minIndent := -1
	for _, line := range lines {
		if line == "" {
			continue
		}
		currentIndent := 0
		for _, r := range line {
			if unicode.IsSpace(r) {
				currentIndent++
			} else {
				break
			}
		}
		if minIndent == -1 || currentIndent < minIndent {
			minIndent = currentIndent
		}
	}

	// 5. Remove that much whitespace from each (non-empty) line and add the specified indent.
	resultLines := make([]string, len(lines))
	for i, line := range lines {
		if line == "" || minIndent == -1 || len(line) < minIndent {
			resultLines[i] = line // Keep empty lines or lines shorter than minIndent as is
		} else {
			resultLines[i] = strings.Repeat(" ", indent) + line[minIndent:]
		}
	}

	return strings.Join(resultLines, "\n")
}

// Render a long command description.
func renderLong(opts CommandOptions, str string) string {
	// Trim indent from string.
	str = trimIndent(str, 0)

	// Inject positional arguments descriptions.
	if strings.Contains(str, "{Arguments}") {
		posArgs, hasPosArgs := getUsePositionalArgs(opts)
		if hasPosArgs {
			str = strings.Replace(str, "{Arguments}", posArgs.Arguments().GetHelpText(), 1)
		} else {
			log.Panic().Msgf("Description text refers to positional arguments but command does not use any")
		}
	}

	// Highlight important keywords
	for _, keyword := range []string{"Note:", "Warning:", "Important:", "PREVIEW:"} {
		str = strings.ReplaceAll(str, keyword, styles.RenderAttention(keyword))
	}

	// Style code blocks and inline code with a different color
	str = styleInlineCode(str)

	// Return final result
	return str
}

// Render a long command description.
func renderExample(str string) string {
	// Trim indent from string.
	str = trimIndent(str, 2)

	// Return final result
	return str
}

// Return whether output should be colored, or an error for an invalid color mode.
func resolveUseColors() (bool, error) {
	colorMode := coalesceString(os.Getenv("METAPLAYCLI_COLOR"), flagColorMode)
	if isTruthy(colorMode) {
		return true, nil
	} else if isFalsy(colorMode) {
		return false, nil
	} else if colorMode == "auto" {
		return styles.DetectColorSupport(), nil
	}
	return false, clierrors.NewUsageErrorf("Invalid color mode (--color or METAPLAYCLI_COLOR): %s. Allowed values are yes/no/auto.", colorMode)
}

// Return true if the value is truthy ('yes', 'y', 'true', '1').
func isTruthy(str string) bool {
	str = strings.ToLower(str)
	return str == "yes" || str == "y" || str == "true" || str == "1"
}

// Return true if the value is falsy ('no', 'n', 'false', '0').
func isFalsy(str string) bool {
	str = strings.ToLower(str)
	return str == "no" || str == "n" || str == "false" || str == "0"
}
