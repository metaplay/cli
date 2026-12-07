/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/hashicorp/go-version"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var gameConfigCmd = &cobra.Command{
	Use:   "gameconfig",
	Short: "[preview] Build game configs and manage them in environments",
	Long: renderLong(nil, `
		PREVIEW: These commands are in preview and subject to change!

		Build the game config archives from their source files, and upload, publish and
		download game configs in an environment.

		The local commands (build, validate, verify, print) run the project's game server
		with 'dotnet run', and need Metaplay SDK Release 40 or later. Configure the paths in
		the 'gameConfig' section of
		metaplay-project.yaml:

		  gameConfig:
		    sourceDir: GameConfigSource
		    staticArchive: Backend/Server/GameConfig/StaticGameConfig.mpa
		    sharedArchives:
		      - WebClient/wwwroot/Assets/SharedGameConfig.mpa

		The paths are relative to metaplay-project.yaml:
		- sourceDir is the directory of the local source files. It is needed only if the
		  game config build reads local files.
		- staticArchive defaults to Server/GameConfig/StaticGameConfig.mpa in the backend directory.
		- sharedArchives defaults to Assets/StreamingAssets/SharedGameConfig.mpa in the Unity
		  project, if 'unityProjectDir' is set.

		The build reads the sources the game's GameConfigBuildIntegration lists first: local
		files by default, or a Google Sheet. Google Sheets are fetched with the service
		account of the game server's 'GoogleSheets' runtime options, for example
		'GoogleSheets:CredentialsPath' in Backend/Server/Config/Options.local.yaml.
	`),
}

func init() {
	rootCmd.AddCommand(gameConfigCmd)
}

// gameConfigServerOptions are the options passed to the game server's game config mode.
// All paths must be absolute. Empty values are left out.
type gameConfigServerOptions struct {
	sources        string
	staticArchive  string
	sharedArchives []string
	archive        string
}

// gameConfigServerArgs returns the 'dotnet' arguments to run the game server's game config
// mode with the given subcommand: 'run --no-build -- --MetaplayGameConfig <subcommand> [options]'.
// The server is built as its own step first; see runGameConfigServer.
func gameConfigServerArgs(subcommand string, opts gameConfigServerOptions) []string {
	args := []string{"run", "--no-build", "--", "--MetaplayGameConfig", subcommand}
	if opts.sources != "" {
		args = append(args, "--sources", opts.sources)
	}
	if opts.staticArchive != "" {
		args = append(args, "--static", opts.staticArchive)
	}
	for _, shared := range opts.sharedArchives {
		args = append(args, "--shared", shared)
	}
	if opts.archive != "" {
		args = append(args, "--archive", opts.archive)
	}
	return args
}

// The first Metaplay SDK release whose game server has the game config mode.
const gameConfigMinSdkMajorVersion = 40

// resolveGameConfigProject resolves the project for a local game config command, and checks that
// its Metaplay SDK has the game server's game config mode. The check comes first, so that an
// older project gets that error and not one about paths it has no use for.
func resolveGameConfigProject(subcommand string) (*metaproj.MetaplayProject, error) {
	project, err := resolveProject()
	if err != nil {
		return nil, err
	}
	if err := requireGameConfigSdkVersion(project, subcommand); err != nil {
		return nil, err
	}
	return project, nil
}

// requireGameConfigSdkVersion returns an error if the project's Metaplay SDK is too old for the
// local game config commands, or if its version cannot be read.
func requireGameConfigSdkVersion(project *metaproj.MetaplayProject, subcommand string) error {
	sdkMetadata, err := project.SdkMetadata()
	if err != nil {
		return clierrors.Wrapf(err, "Could not read the project's Metaplay SDK version, which 'metaplay gameconfig %s' needs to check", subcommand).
			WithSuggestion("Check that 'sdkRootDir' in metaplay-project.yaml points to the Metaplay SDK, and that its version.yaml is intact")
	}
	return checkGameConfigSdkVersion(sdkMetadata.SdkVersion, subcommand)
}

// checkGameConfigSdkVersion returns an error if sdkVersion is older than the first release with
// the game server's game config mode. Compares only the major version, so that the pre-release
// builds of that release are accepted too.
func checkGameConfigSdkVersion(sdkVersion *version.Version, subcommand string) error {
	major := sdkVersion.Segments()[0]
	if major >= gameConfigMinSdkMajorVersion {
		return nil
	}
	return clierrors.Newf("'metaplay gameconfig %s' needs Metaplay SDK Release %d or later. This project uses Release %d.", subcommand, gameConfigMinSdkMajorVersion, major).
		WithSuggestion("Build game configs in the Unity editor (Metaplay > Game Config Build), or with your project's own build tool, or upgrade the SDK.")
}

// runGameConfigServer runs the project's game server in game config mode, and maps its
// exit code to an error. The project must come from resolveGameConfigProject.
func runGameConfigServer(ctx context.Context, project *metaproj.MetaplayProject, subcommand string, opts gameConfigServerOptions) error {
	sdkMetadata, err := project.SdkMetadata()
	if err != nil {
		return err
	}
	if err := checkDotnetSdkVersion(ctx, sdkMetadata.MinDotnetSdkVersion); err != nil {
		return err
	}

	serverDir := project.GetServerDir()

	// Build as its own step, so that a compile error is not reported as a game config failure:
	// 'dotnet run' exits with the same code for both.
	log.Debug().Msgf("%s$ dotnet build", serverDir)
	if err := execChildInteractive(ctx, serverDir, "dotnet", []string{"build", "--nologo", "--verbosity", "quiet"}, commonDotnetEnvVars); err != nil {
		if _, ok := errors.AsType[*SignaledError](err); ok {
			return err
		}
		return clierrors.Wrap(err, "Failed to build the game server .NET project; see the output above")
	}

	args := gameConfigServerArgs(subcommand, opts)
	log.Debug().Msgf("%s$ dotnet %s", serverDir, strings.Join(args, " "))
	return gameConfigServerError(subcommand, execChildInteractive(ctx, serverDir, "dotnet", args, commonDotnetEnvVars))
}

// gameConfigServerError maps an error from running the game server's game config mode to a
// user-facing error. The server exits with 1 on a build or validation failure or a verify
// mismatch, and with 2 on a usage error. Its own output explains the failure.
func gameConfigServerError(subcommand string, err error) error {
	if err == nil {
		return nil
	}
	// Leave interruptions as they are, for wasInterrupted() to recognize.
	if _, ok := errors.AsType[*SignaledError](err); ok {
		return err
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		switch exitErr.ExitCode() {
		case 1:
			switch subcommand {
			case "build":
				return clierrors.New("Game config build failed; see the output above")
			case "validate":
				return clierrors.New("Game config validation failed; see the output above")
			case "verify":
				return clierrors.New("Game config archives do not match the sources, or the build failed; see the output above").
					WithSuggestion("Run 'metaplay gameconfig build' and commit the updated archives")
			default:
				return clierrors.Newf("Game config %s failed; see the output above", subcommand)
			}
		case 2:
			return clierrors.Newf("The game server rejected the 'gameconfig %s' arguments; see the output above", subcommand).
				WithSuggestion("Check that the project's Metaplay SDK version supports the 'metaplay gameconfig' commands")
		}
	}
	return clierrors.Wrapf(err, "Failed to run the game server's game config %s", subcommand)
}

// absGameConfigPath returns path as an absolute path. Command-line paths are relative to the
// working directory, and the project's paths are relative to it as well.
func absGameConfigPath(path string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", clierrors.Wrapf(err, "Failed to resolve path '%s'", path)
	}
	return absPath, nil
}

// resolveGameConfigSourceDir returns the absolute game config source directory: flagSources if
// set, otherwise the project's 'gameConfig.sourceDir'. The directory must exist. Returns "" if
// neither is set: the game server then reports it if the build reads local files.
func resolveGameConfigSourceDir(project *metaproj.MetaplayProject, flagSources string) (string, error) {
	sourceDir := flagSources
	if sourceDir == "" {
		sourceDir = project.GetGameConfigSourceDir()
	}
	if sourceDir == "" {
		return "", nil
	}
	absDir, err := absGameConfigPath(sourceDir)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absDir)
	if err != nil || !info.IsDir() {
		return "", clierrors.Newf("Game config source directory '%s' does not exist", absDir).
			WithSuggestion("Check 'gameConfig.sourceDir' in metaplay-project.yaml, or the --sources flag")
	}
	return absDir, nil
}

// resolveGameConfigStaticArchive returns the absolute path of the static game config archive:
// flagStatic if set, otherwise the project's 'gameConfig.staticArchive' or its default.
func resolveGameConfigStaticArchive(project *metaproj.MetaplayProject, flagStatic string) (string, error) {
	if flagStatic != "" {
		return absGameConfigPath(flagStatic)
	}
	return absGameConfigPath(project.GetGameConfigStaticArchive())
}

// resolveGameConfigSharedArchives returns the absolute paths of the shared game config archives:
// flagShared if set, otherwise the project's 'gameConfig.sharedArchives' or its default.
func resolveGameConfigSharedArchives(project *metaproj.MetaplayProject, flagShared []string) ([]string, error) {
	paths := flagShared
	if len(paths) == 0 {
		var err error
		if paths, err = project.GetGameConfigSharedArchives(); err != nil {
			return nil, err
		}
	}
	absPaths := make([]string, len(paths))
	for ndx, path := range paths {
		absPath, err := absGameConfigPath(path)
		if err != nil {
			return nil, err
		}
		absPaths[ndx] = absPath
	}
	return absPaths, nil
}

// resolveGameConfigArchiveOptions resolves the source directory and all archive paths, for the
// commands that build archives or compare them with the sources.
func resolveGameConfigArchiveOptions(project *metaproj.MetaplayProject, flagSources, flagStatic string, flagShared []string) (gameConfigServerOptions, error) {
	sourceDir, err := resolveGameConfigSourceDir(project, flagSources)
	if err != nil {
		return gameConfigServerOptions{}, err
	}
	staticArchive, err := resolveGameConfigStaticArchive(project, flagStatic)
	if err != nil {
		return gameConfigServerOptions{}, err
	}
	sharedArchives, err := resolveGameConfigSharedArchives(project, flagShared)
	if err != nil {
		return gameConfigServerOptions{}, err
	}
	return gameConfigServerOptions{
		sources:        sourceDir,
		staticArchive:  staticArchive,
		sharedArchives: sharedArchives,
	}, nil
}

// gameConfigArchiveFlags are the flags of the commands that build the archives or compare them
// with the sources.
type gameConfigArchiveFlags struct {
	flagSources string
	flagStatic  string
	flagShared  []string
}

// register adds the flags to a command. verb says what the command does to the archives.
func (f *gameConfigArchiveFlags) register(flags *pflag.FlagSet, verb string) {
	flags.StringVar(&f.flagSources, "sources", "", gameConfigSourcesFlagUsage)
	flags.StringVar(&f.flagStatic, "static", "", fmt.Sprintf("Path of the static (server) archive to %s (default: 'gameConfig.staticArchive' in metaplay-project.yaml)", verb))
	flags.StringArrayVar(&f.flagShared, "shared", nil, fmt.Sprintf("Path of a shared (client) archive to %s; repeat for several (default: 'gameConfig.sharedArchives' in metaplay-project.yaml)", verb))
}

// run resolves the paths, logs them under title and runs the game server's subcommand on them.
func (f *gameConfigArchiveFlags) run(ctx context.Context, subcommand, title, successMessage string) error {
	project, err := resolveGameConfigProject(subcommand)
	if err != nil {
		return err
	}

	opts, err := resolveGameConfigArchiveOptions(project, f.flagSources, f.flagStatic, f.flagShared)
	if err != nil {
		return err
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle(title))
	log.Info().Msg("")
	logGameConfigArchives(opts)

	if err := runGameConfigServer(ctx, project, subcommand, opts); err != nil {
		return err
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderSuccess(successMessage))
	return nil
}

// gameConfigSourcesFlagUsage is the usage text of the --sources flag.
const gameConfigSourcesFlagUsage = "Directory of the local game config source files, if the build reads any (default: 'gameConfig.sourceDir' in metaplay-project.yaml)"

// renderGameConfigSourceDir returns the source directory for logging. The game server prints
// the sources the build reads, so a project without local files needs no more than this.
func renderGameConfigSourceDir(sourceDir string) string {
	if sourceDir == "" {
		return "none configured"
	}
	return styles.RenderTechnical(sourceDir)
}

// logGameConfigArchives logs the source directory and archive paths of a build or verify.
func logGameConfigArchives(opts gameConfigServerOptions) {
	log.Info().Msgf("Source files:   %s", renderGameConfigSourceDir(opts.sources))
	log.Info().Msgf("Static archive: %s", styles.RenderTechnical(opts.staticArchive))
	for _, shared := range opts.sharedArchives {
		log.Info().Msgf("Shared archive: %s", styles.RenderTechnical(shared))
	}
	log.Info().Msg("")
}
