/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/envapi"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Recommended minimum Docker engine version. Old versions have problems with
// cross-architecture builds. 28.0.0 was published in Feb 2025.
var recommendedDockerEngineVersion = semver.MustParse("28.0.0")

// Build docker image for the project.
type buildImageOpts struct {
	UsePositionalArgs

	argImageName string
	extraArgs    []string
	buildFlags   serverImageBuildFlags
}

// serverImageBuildFlags are the flags that control a server image build, shared
// by 'build image' and 'deploy server --build'.
type serverImageBuildFlags struct {
	flagEngine        string
	flagArchitectures []string
	flagCommitID      string
	flagBuildNumber   string
}

// serverImageBuildFlagNames are the names of the flags addServerImageBuildFlags registers.
func serverImageBuildFlagNames() []string {
	flags := pflag.NewFlagSet("", pflag.ContinueOnError)
	addServerImageBuildFlags(flags, &serverImageBuildFlags{})
	names := []string{}
	flags.VisitAll(func(flag *pflag.Flag) { names = append(names, flag.Name) })
	return names
}

func addServerImageBuildFlags(flags *pflag.FlagSet, f *serverImageBuildFlags) {
	flags.StringVar(&f.flagEngine, "engine", "buildx", "Docker build engine to use ('buildx' or 'buildkit' [deprecated])")
	flags.StringSliceVar(&f.flagArchitectures, "architecture", []string{"amd64"}, "Architectures of build targets (comma-separated), eg, 'amd64' or 'amd64,arm64'")
	flags.StringVar(&f.flagCommitID, "commit-id", "", "Git commit SHA hash or similar, eg, '7d1ebc858b'")
	flags.StringVar(&f.flagBuildNumber, "build-number", "", "Number identifying this build, eg, '715'")
}

// validate refuses an unknown build engine or architecture, and several
// architectures with an engine that cannot build them at once.
func (f serverImageBuildFlags) validate() error {
	if err := validateBuildEngine(f.flagEngine); err != nil {
		return clierrors.WrapUsageError(err, "Invalid Docker build engine").
			WithSuggestion("Use --engine=buildx (buildkit is deprecated)")
	}

	// Validate target architectures.
	validArchitectures := []string{"amd64", "arm64"}
	if len(f.flagArchitectures) == 0 {
		return clierrors.NewUsageError("No target architecture specified").
			WithSuggestion("Use --architecture=amd64 or --architecture=arm64")
	}
	for _, arch := range f.flagArchitectures {
		if !slices.Contains(validArchitectures, arch) {
			return clierrors.NewUsageErrorf("Invalid architecture '%s'", arch).
				WithDetails(fmt.Sprintf("Valid architectures: %v", validArchitectures)).
				WithSuggestion("Use --architecture=amd64 or --architecture=arm64")
		}
	}

	// Only buildx supports building multiple architectures at once.
	if f.flagEngine == "buildkit" && len(f.flagArchitectures) > 1 {
		return clierrors.NewUsageError("BuildKit does not support multi-architecture builds").
			WithSuggestion("Use --engine=buildx for multi-arch builds, or build for only one architecture")
	}

	return nil
}

func init() {
	o := buildImageOpts{}

	args := o.Arguments()
	args.AddStringArgumentOpt(&o.argImageName, "IMAGE", "Docker image name (optional) and tag, eg, 'mygame:20260601-153000-1a27c25' or '20260601-153000-1a27c25'.")
	args.SetExtraArgs(&o.extraArgs, "Passed as-is to docker build.")

	cmd := &cobra.Command{
		Use:     "image [IMAGE] [flags] [-- EXTRA_ARGS]",
		Aliases: []string{"i"},
		Short:   "Build a Docker image of the server components that can be deployed in the cloud",
		Run:     runCommand(&o),
		Long: renderLong(&o, `
			Build a Docker image of your project to be deployed in the cloud.
			The built image contains both the game server (C# project), the LiveOps
			Dashboard, and the BotClient.

			{Arguments}

			Related commands:
			- 'metaplay deploy server ...' to push and deploy the game server image into a cloud environment.
			- 'metaplay deploy server ENVIRONMENT --build' to build, push, and deploy in one step.
			- 'metaplay image push ...' to push the built image into a target environment's registry.
		`),
		Example: renderExample(`
			# Build Docker image, produces image named '<projectID>:YYYYMMDD-HHMMSS-COMMIT_ID'.
			metaplay build image

			# Specify only the tag, produces image named '<projectID>:20260601-153000-1a27c25'.
			metaplay build image 20260601-153000-1a27c25

			# Build a project from another directory.
			metaplay -p ../MyProject build image

			# In CI, generate the tag in the same YYYYMMDD-HHMMSS-COMMIT_ID format and pass it
			# explicitly, so that later steps can refer to it. Tags in this format are unique, and
			# sort in the order the images were built.
			export IMAGE_TAG="$(date -u +%Y%m%d-%H%M%S)-$COMMIT_ID"
			metaplay build image mygame:$IMAGE_TAG --commit-id=$COMMIT_ID --build-number=$BUILD_NUMBER

			# Build an image to be run on an arm64 machine.
			metaplay build image mygame:20260601-153000-1a27c25 --architecture=arm64

			# Build a multi-arch image for both amd64 and arm64 (only supported with 'buildx').
			metaplay build image mygame:20260601-153000-1a27c25 --architecture=amd64,arm64

			# Pass extra arguments to the docker build.
			metaplay build image mygame:20260601-153000-1a27c25 -- --build-arg FOO=BAR
		`),
	}

	buildCmd.AddCommand(cmd)

	addServerImageBuildFlags(cmd.Flags(), &o.buildFlags)
}

func (o *buildImageOpts) Prepare(cmd *cobra.Command, args []string) error {
	if err := o.buildFlags.validate(); err != nil {
		return err
	}

	// Handle image name.
	if o.argImageName == "" {
		o.argImageName = "<projectID>:<autotag>"
	} else if strings.Contains(o.argImageName, ":") {
		// Full name specified, use as-is
	} else {
		// Only tag specified, prefix with projectID
		o.argImageName = fmt.Sprintf("<projectID>:%s", o.argImageName)
	}

	return nil
}

func (o *buildImageOpts) Run(cmd *cobra.Command) error {
	ctx := cmd.Context()
	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle("Build Docker Image"))
	log.Info().Msg("")

	// Find & load the project config file.
	project, err := resolveProject()
	if err != nil {
		return err
	}

	build, err := prepareServerImageBuild(ctx, project, o.argImageName, o.buildFlags, o.extraArgs)
	if err != nil {
		return err
	}
	if err := build.run(ctx); err != nil {
		return err
	}

	log.Info().Msg("")
	log.Info().Msg("You can deploy the image to a cloud environment using:")
	log.Info().Msgf(styles.RenderTechnical("  metaplay deploy server ENVIRONMENT %s"), build.params.imageName)

	envsIDs := []string{}
	for _, env := range project.Config.Environments {
		envsIDs = append(envsIDs, styles.RenderTechnical(env.HumanID))
	}
	log.Info().Msgf("Available environments: %s", strings.Join(envsIDs, ", "))

	return nil
}

// serverImageBuild is a server image build whose inputs have been resolved and
// whose tools have been checked, ready to run.
type serverImageBuild struct {
	params             buildDockerImageParams
	sdkVersion         string
	commitIDBadge      string
	buildNumberBadge   string
	dockerVersionStr   string
	dockerVersionBadge string
}

// prepareServerImageBuild resolves the image name, commit ID and build number,
// and checks that Docker and the build engine are available, without building.
// flags must have passed validate(). imageNameTemplate may contain '<projectID>' and '<autotag>'.
func prepareServerImageBuild(ctx context.Context, project *metaproj.MetaplayProject, imageNameTemplate string, flags serverImageBuildFlags, extraArgs []string) (*serverImageBuild, error) {
	sdkVersion, err := project.SdkVersion()
	if err != nil {
		return nil, err
	}

	// Log extra arguments.
	if len(extraArgs) > 0 {
		log.Debug().Msgf("Extra args to docker: %s", strings.Join(extraArgs, " "))
	}

	// Auto-detect git commit ID
	commitID := flags.flagCommitID
	commitIDBadge := ""
	if commitID == "" {
		commitID = detectEnvVar([]string{
			"GIT_COMMIT", "GITHUB_SHA", "CI_COMMIT_SHA", "CIRCLE_SHA1", "TRAVIS_COMMIT",
			"BUILD_SOURCEVERSION", "BITBUCKET_COMMIT", "BUILD_VCS_NUMBER", "BUILDKITE_COMMIT", "DRONE_COMMIT_SHA",
			"SEMAPHORE_GIT_SHA",
		})
		if commitID != "" {
			commitIDBadge = styles.RenderMuted("(auto-detected)")
		} else {
			commitID = "none" // default if not specified
			commitIDBadge = styles.RenderWarning("[unable to auto-detect; specify with --commit-id=<id>]")
		}
	}

	// Auto-detect build number
	buildNumber := flags.flagBuildNumber
	buildNumberBadge := ""
	if buildNumber == "" {
		buildNumber = detectEnvVar([]string{
			"BUILD_NUMBER", "GITHUB_RUN_NUMBER", "CI_PIPELINE_IID", "CIRCLE_BUILD_NUM", "TRAVIS_BUILD_NUMBER",
			"BUILD_BUILDNUMBER", "BITBUCKET_BUILD_NUMBER", "BUILDKITE_BUILD_NUMBER", "DRONE_BUILD_NUMBER",
			"SEMAPHORE_BUILD_NUMBER",
		})
		if buildNumber != "" {
			buildNumberBadge = styles.RenderMuted("(auto-detected)")
		} else {
			buildNumber = "none" // default if not specified
			buildNumberBadge = styles.RenderWarning("[unable to auto-detect; specify with --build-number=<number>]")
		}
	}

	// Resolve image name to use: fill in <autotag> with YYYYMMDD-HHMMSS[-COMMIT_ID]
	// and <projectID> with the project's human ID.
	log.Debug().Msgf("Image name template: %s", imageNameTemplate)
	imageName := imageNameTemplate
	if strings.Contains(imageName, "<autotag>") {
		// Generate auto-tag in format YYYYMMDD-HHMMSS[-COMMIT_ID]
		autoTag := time.Now().UTC().Format("20060102-150405")
		if commitID != "" && commitID != "none" {
			autoTag = fmt.Sprintf("%s-%s", autoTag, commitID)
		}
		imageName = strings.ReplaceAll(imageName, "<autotag>", autoTag)
	}
	imageName = strings.ReplaceAll(imageName, "<projectID>", project.Config.ProjectHumanID)

	if strings.HasSuffix(imageName, ":latest") {
		return nil, clierrors.New("Cannot build image with tag 'latest'").
			WithSuggestion("Use a unique tag like 'mygame:20260601-153000-1a27c25'")
	}

	// Check that docker is installed and running
	log.Debug().Msgf("Check that docker is available")
	err = checkDockerAvailable(ctx)
	if err != nil {
		return nil, err
	}

	// Check Docker version: warn if using old versions
	dockerVersionInfo, dockerUpgradeRecommended, err := checkDockerVersion(ctx)
	if err != nil {
		log.Warn().Msgf("Warning: Failed to check Docker version: %v", err)
	}

	if flags.flagEngine == "buildkit" {
		log.Warn().Msgf("%s --engine=buildkit is deprecated and will be removed in a future release. Migrate to buildx (the default).", styles.RenderWarning("Deprecation:"))
	}

	// Check that the build engine is available.
	err = checkBuildEngineAvailable(ctx, flags.flagEngine)
	if err != nil {
		return nil, err
	}

	// Resolve target platforms.
	platforms := []string{}
	for _, arch := range flags.flagArchitectures {
		platforms = append(platforms, fmt.Sprintf("linux/%s", arch))
	}

	// Resolve Docker version string and badge for the build summary.
	dockerVersionStr := "unknown"
	dockerVersionBadge := ""
	if dockerVersionInfo == nil {
		dockerVersionBadge = styles.RenderWarning("[unable to check version]")
	} else {
		dockerVersionStr = dockerVersionInfo.Server.Version
		if dockerUpgradeRecommended {
			dockerVersionBadge = styles.RenderWarning("[version is old; upgrade recommended]")
		}
	}

	return &serverImageBuild{
		params: buildDockerImageParams{
			project:     project,
			imageName:   imageName,
			buildEngine: flags.flagEngine,
			platforms:   platforms,
			commitID:    commitID,
			buildNumber: buildNumber,
			extraArgs:   extraArgs,
		},
		sdkVersion:         sdkVersion.String(),
		commitIDBadge:      commitIDBadge,
		buildNumberBadge:   buildNumberBadge,
		dockerVersionStr:   dockerVersionStr,
		dockerVersionBadge: dockerVersionBadge,
	}, nil
}

// run prints what is about to be built, builds it, and reports success.
func (b *serverImageBuild) run(ctx context.Context) error {
	b.printSummary()
	if err := buildDockerImage(ctx, b.params); err != nil {
		return err
	}
	log.Info().Msg("")
	log.Info().Msgf("✅ %s %s", styles.RenderSuccess("Successfully built docker image"), styles.RenderTechnical(b.params.imageName))
	return nil
}

func (b *serverImageBuild) printSummary() {
	log.Info().Msgf("Project ID:          %s", styles.RenderTechnical(b.params.project.Config.ProjectHumanID))
	log.Info().Msgf("Metaplay SDK:        %s", styles.RenderTechnical(b.sdkVersion))
	log.Info().Msgf("Docker image:        %s", styles.RenderTechnical(b.params.imageName))
	log.Info().Msgf("Commit ID            %s %s", styles.RenderTechnical(b.params.commitID), b.commitIDBadge)
	log.Info().Msgf("Build number:        %s %s", styles.RenderTechnical(b.params.buildNumber), b.buildNumberBadge)
	log.Info().Msgf("Target platform(s):  %s", styles.RenderTechnical(strings.Join(b.params.platforms, ", ")))
	log.Info().Msgf("Docker version:      %s %s", styles.RenderTechnical(b.dockerVersionStr), b.dockerVersionBadge)
	log.Info().Msgf("Docker build engine: %s", styles.RenderTechnical(b.params.buildEngine))
}

// Find the first non-empty environment variable from a list of keys.
// If none of the keys have a value, return an empty string.
func detectEnvVar(keys []string) string {
	for _, key := range keys {
		if val, ok := os.LookupEnv(key); ok {
			return val
		}
	}
	return ""
}

func validateBuildEngine(engine string) error {
	validBuildEngines := []string{"buildx", "buildkit"}
	if slices.Contains(validBuildEngines, engine) {
		return nil
	}
	return fmt.Errorf("invalid Docker build engine '%s', must be one of: %v", engine, validBuildEngines)
}

// runCommandAndDiscardOutput runs a command for its exit status only. On failure, the error
// includes the command's stderr, or is ctx's error if ctx ended.
func runCommandAndDiscardOutput(ctx context.Context, command string, args ...string) error {
	_, err := runCommandAndCaptureStdout(ctx, command, args...)
	return err
}

// runCommandAndCaptureStdout runs a command and returns its stdout. On failure, the error includes
// the command's stderr, or is ctx's error if ctx ended.
func runCommandAndCaptureStdout(ctx context.Context, command string, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, command, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	// Bound the wait for stderr to close after the process exits or ctx kills it: a child process
	// (such as a docker CLI plugin) can hold the pipe open, and Output would then never return.
	cmd.WaitDelay = 5 * time.Second
	output, err := cmd.Output()
	// Output returns ErrWaitDelay only when the process itself exited successfully, so treat it as success.
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		trimmed := strings.TrimSpace(stderr.String())
		// Keep the end of stderr, where the error is: warnings (such as invalid plugins) come first.
		if len(trimmed) > 1000 {
			trimmed = "(truncated)..." + trimmed[len(trimmed)-1000:]
		}
		if trimmed != "" {
			return nil, fmt.Errorf("%w: %s", err, trimmed)
		}
		return nil, fmt.Errorf("command failed: %w", err)
	}
	return output, nil
}

// executeCommand runs a command with the given arguments in the specified working directory.
func executeCommand(ctx context.Context, workingDir string, env []string, command string, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Env = env
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Dir = workingDir
	// startCmd installs a no-op Cancel + 10s WaitDelay so docker CLI can
	// forward SIGTERM to its --rm container and drain a daemon-side build
	// cancel before being force-killed.
	cleanup, err := startCmd(cmd)
	if err != nil {
		return err
	}
	defer cleanup()
	return cmd.Wait()
}

// rebasePath calculates a new path for `targetPath` such that it is relative
// to `newBaseDir` instead of current working directory.
func rebasePath(targetPath, newBaseDir string) (string, error) {
	// Resolve absolute directories of new base path & target path.
	absNewBaseDir, err := filepath.Abs(newBaseDir)
	if err != nil {
		return "", fmt.Errorf("failed to resolve absolute base path: %w", err)
	}
	absTargetPath, err := filepath.Abs(targetPath)
	if err != nil {
		return "", fmt.Errorf("failed to resolve absolute target path: %w", err)
	}

	// Compute the relative path to the new base.
	relativePath, err := filepath.Rel(absNewBaseDir, absTargetPath)
	if err != nil {
		return "", fmt.Errorf("failed to resolve relative path: %w", err)
	}

	// log.Debug().Msgf("Rebase %s onto %s -> %s", targetPath, newBaseDir, relativePath)
	// log.Debug().Msgf("  absNewBaseDir=%s, absTargetPath=%s", absNewBaseDir, absTargetPath)

	return relativePath, nil
}

// checkDockerAvailable checks that the docker CLI is installed and that the daemon it talks to is
// running. Commands that run the docker CLI use it: the CLI also follows 'docker context', which
// the API client (envapi.NewDockerClient) does not. Waiting is bounded and reported as for the API
// client, by envapi.WaitForDocker.
func checkDockerAvailable(ctx context.Context) error {
	err := envapi.WaitForDocker(ctx, envapi.LogWaiting, func(ctx context.Context) error {
		return runCommandAndDiscardOutput(ctx, "docker", "info")
	})
	if err == nil || ctx.Err() != nil {
		return err // Available, or cancelled (runCommand reports cancellation)
	}
	return envapi.ExplainDockerUnavailable(err)
}

// Check that the specified docker build engine is available.
func checkBuildEngineAvailable(ctx context.Context, buildEngine string) error {
	log.Debug().Msgf("Check that build engine %s is available", buildEngine)

	switch buildEngine {
	case "buildx":
		err := runCommandAndDiscardOutput(ctx, "docker", "buildx", "version")
		if err != nil {
			return clierrors.Wrap(err, "Docker buildx is not available").
				WithSuggestion("Install Docker buildx or use --engine=buildkit instead")
		}
	}

	return nil
}

// dockerVersionInfo represents the JSON output from docker version command
type dockerVersionInfo struct {
	Client struct {
		Version    string `json:"Version"`
		ApiVersion string `json:"ApiVersion"`
		GitCommit  string `json:"GitCommit"`
		GoVersion  string `json:"GoVersion"`
		Os         string `json:"Os"`
		Arch       string `json:"Arch"`
		BuildTime  string `json:"BuildTime"`
	} `json:"Client"`
	Server struct {
		Platform struct {
			Name string `json:"Name"`
		} `json:"Platform"`
		Version       string `json:"Version"`
		ApiVersion    string `json:"ApiVersion"`
		MinAPIVersion string `json:"MinAPIVersion"`
		GitCommit     string `json:"GitCommit"`
		GoVersion     string `json:"GoVersion"`
		Os            string `json:"Os"`
		Arch          string `json:"Arch"`
		KernelVersion string `json:"KernelVersion"`
		BuildTime     string `json:"BuildTime"`
	} `json:"Server"`
}

// truncateForLog shortens s to at most n runes, adding an ellipsis suffix when truncated.
func truncateForLog(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "...(truncated)"
}

// Check Docker version and return parsed server version
func checkDockerVersion(ctx context.Context) (*dockerVersionInfo, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	// Get Docker version in JSON format to access server version
	// Use the explicit Go template syntax instead of the `json` shorthand —
	// the shorthand was added in Docker CLI 22.06 and older clients render
	// it as the literal string "json".
	var output []byte
	err := envapi.WaitForDocker(ctx, envapi.LogWaiting, func(ctx context.Context) error {
		var err error
		output, err = runCommandAndCaptureStdout(ctx, "docker", "version", "--format", "{{json .}}")
		return err
	})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, ctxErr
		}
		return nil, false, fmt.Errorf("failed to get Docker version: %w", err)
	}

	var versionInfo dockerVersionInfo
	if err := json.Unmarshal(output, &versionInfo); err != nil {
		log.Debug().
			Err(err).
			Str("stdout", truncateForLog(string(output), 500)).
			Msgf("Could not parse Docker version JSON output")
		return nil, false, nil // Don't fail the build if we can't parse the version
	}

	log.Debug().Msgf("Docker server version: %s", versionInfo.Server.Version)
	engineVersion, err := semver.NewVersion(versionInfo.Server.Version)
	if err != nil {
		log.Debug().Err(err).Msgf("Could not parse server version string: %s", versionInfo.Server.Version)
		return nil, false, nil
	}

	// Recommend upgrade for old versions
	upgradeRecommended := engineVersion.LessThan(recommendedDockerEngineVersion)

	return &versionInfo, upgradeRecommended, nil
}

// buildDockerImageParams contains all parameters needed for building a Docker image
type buildDockerImageParams struct {
	project     *metaproj.MetaplayProject // Metaplay project to build
	imageName   string                    // Name of the built image
	buildEngine string                    // Docker build engine to use (buildx, buildkit)
	platforms   []string                  // Platforms to build for (e.g. linux/amd64, linux/arm64)
	commitID    string                    // Commit ID to use for the build
	buildNumber string                    // Build number to use for the build
	extraArgs   []string                  // Extra arguments to pass to docker build
	target      string                    // Optional: Dockerfile stage to build
}

// buildDockerImage builds a Docker image with the given parameters.
func buildDockerImage(ctx context.Context, params buildDockerImageParams) error {
	// Resolve docker build root directory. All other paths need to be made relative to it.
	buildRootDir := params.project.GetBuildRootDir()

	// A project on the SDK's NuGet packages gets the SDK release's files as a named build context,
	// which the legacy builder of 'docker build' doesn't know.
	if params.project.UsesSdkPackages() && params.buildEngine != "buildx" {
		return clierrors.Newf("A project on the SDK's NuGet packages builds its images with buildx, not %s", params.buildEngine).
			WithSuggestion("Use --engine=buildx, the default")
	}

	// The SDK's files: the project's MetaplaySDK directory, or for a project on the SDK's NuGet
	// packages, the files of its SDK release.
	sdkRootPath, err := sdkFilesDir(ctx, params.project)
	if err != nil {
		return err
	}
	if _, err := os.Stat(sdkRootPath); os.IsNotExist(err) {
		return clierrors.Newf("Metaplay SDK directory not found: %s", sdkRootPath).
			WithSuggestion("Check that 'sdkRootDir' in metaplay-project.yaml points to the correct location")
	}

	// A project on the SDK's NuGet packages builds with a Dockerfile of its own.
	dockerFileName := "Dockerfile.server"
	if params.project.UsesSdkPackages() {
		dockerFileName = sdkPackagesDockerfile
	}
	dockerFilePath := filepath.Join(sdkRootPath, dockerFileName)
	if _, err := os.Stat(dockerFilePath); os.IsNotExist(err) {
		return clierrors.Newf("Cannot find %s at %s", dockerFileName, dockerFilePath).
			WithSuggestion("Make sure the Metaplay SDK is properly installed")
	}

	// Check project root directory.
	projectBackendDir := params.project.GetBackendDir()
	if _, err := os.Stat(projectBackendDir); os.IsNotExist(err) {
		return clierrors.Newf("Project backend directory not found: %s", projectBackendDir).
			WithSuggestion("Check that 'backendDir' in metaplay-project.yaml points to the correct location")
	}

	// Check SharedCode directory.
	sharedCodeDir := params.project.GetSharedCodeDir()
	if _, err := os.Stat(sharedCodeDir); os.IsNotExist(err) {
		return clierrors.Newf("Shared code directory not found: %s", sharedCodeDir).
			WithSuggestion("Check that 'sharedCodeDir' in metaplay-project.yaml points to the correct location")
	}

	// Rebase paths to be relative to docker build root. A project on the SDK's NuGet packages builds
	// from its root (its buildRootDir is '.'), and the SDK release's files are outside it: the build
	// gets them as the 'sdk' build context.
	var layoutArgs []string
	var rebasedDockerFilePath string
	if params.project.UsesSdkPackages() {
		absSdkRootPath, err := filepath.Abs(sdkRootPath)
		if err != nil {
			return clierrors.Wrap(err, "Failed to resolve path to the SDK files")
		}
		rebasedDockerFilePath = filepath.Join(absSdkRootPath, dockerFileName)
		layoutArgs = []string{"--build-context", "sdk=" + absSdkRootPath}
	} else {
		rebasedSdkRoot, err := rebasePath(sdkRootPath, buildRootDir)
		if err != nil {
			return clierrors.Wrap(err, "Failed to resolve path to MetaplaySDK/ from build root")
		}
		rebasedDockerFilePath, err = rebasePath(dockerFilePath, buildRootDir)
		if err != nil {
			return clierrors.Wrap(err, "Failed to resolve path to Dockerfile.server from build root")
		}
		rebasedProjectRoot, err := rebasePath(params.project.RelativeDir, buildRootDir)
		if err != nil {
			return clierrors.Wrap(err, "Failed to resolve path to project root from build root")
		}
		layoutArgs = []string{
			"--build-arg", "SDK_ROOT=" + filepath.ToSlash(rebasedSdkRoot),
			"--build-arg", "PROJECT_ROOT=" + filepath.ToSlash(rebasedProjectRoot),
		}
	}

	// Rebase paths relative to project root dir (where metaplay-project.yaml is located).
	rebasedBackendDir, err := rebasePath(projectBackendDir, params.project.RelativeDir)
	if err != nil {
		return clierrors.Wrap(err, "Failed to resolve path to backend directory from project root")
	}
	rebasedSharedCodeDir, err := rebasePath(sharedCodeDir, params.project.RelativeDir)
	if err != nil {
		return clierrors.Wrap(err, "Failed to resolve path to shared code directory from project root")
	}

	// Silence docker's recomendation messages at end-of-build.
	dockerEnv := os.Environ()
	dockerEnv = append(dockerEnv, "DOCKER_CLI_HINTS=false")

	// Handle build engine differences.
	var buildEngineArgs []string
	switch params.buildEngine {
	case "buildkit":
		dockerEnv = append(dockerEnv, "DOCKER_BUILDKIT=1")
		buildEngineArgs = []string{"build"}
	case "buildx":
		buildEngineArgs = []string{"buildx", "build", "--load"}
	default:
		log.Panic().Msgf("Unsupported docker build engine: %s", params.buildEngine)
	}

	// Resolve .NET runtime version to build project for, expects '<major>.<minor>'.
	projectDotnetVersionSegments := params.project.Config.DotnetRuntimeVersion.Segments()
	projectDotnetVersion := fmt.Sprintf("%d.%d", projectDotnetVersionSegments[0], projectDotnetVersionSegments[1])

	// Resolve final docker build invocation
	dockerArgs := slices.Concat(
		buildEngineArgs,
		[]string{
			"--pull",
			"-t", params.imageName,
			"-f", filepath.ToSlash(rebasedDockerFilePath),
			"--build-arg", "BACKEND_DIR=" + filepath.ToSlash(rebasedBackendDir),
			"--build-arg", "SHARED_CODE_DIR=" + filepath.ToSlash(rebasedSharedCodeDir),
			"--build-arg", "METAPLAY_DOTNET_SDK_VERSION=" + projectDotnetVersion,
			"--build-arg", fmt.Sprintf("PROJECT_ID=%s", params.project.Config.ProjectHumanID),
			"--build-arg", fmt.Sprintf("BUILD_NUMBER=%s", params.buildNumber),
			"--build-arg", fmt.Sprintf("COMMIT_ID=%s", params.commitID),
		},
		layoutArgs,
	)

	// If target platform is specified, set it explicitly.
	if len(params.platforms) > 0 {
		dockerArgs = append(
			dockerArgs,
			"--platform", strings.Join(params.platforms, ","))
	}

	// Add target if specified (for multi-stage builds)
	if params.target != "" {
		dockerArgs = append(dockerArgs, "--target", params.target)
	}
	dockerArgs = append(dockerArgs, params.extraArgs...)
	dockerArgs = append(dockerArgs, ".")
	log.Info().Msg("")
	log.Info().Msgf(styles.RenderMuted("docker %s"), strings.Join(dockerArgs, " "))
	log.Info().Msg("")

	// Execute the docker build
	if err := executeCommand(ctx, buildRootDir, dockerEnv, "docker", dockerArgs...); err != nil {
		printBitbucketRequirementsBanner()
		return clierrors.Wrap(err, "Docker build failed").
			WithSuggestion("Check the build output above for details")
	}

	return nil
}

// printBitbucketRequirementsBanner prints a prominent banner reminding the user
// of Metaplay's Bitbucket Pipelines requirements (runtime v3, default-image:5).
// These cannot be detected from inside the build, so we surface them on failure
// as a hint about the most likely cause.
func printBitbucketRequirementsBanner() {
	// BITBUCKET_PIPELINE_UUID can be empty/missing on some runs — check several
	// well-known Bitbucket env vars to reliably detect Pipelines.
	bbVars := []string{"BITBUCKET_BUILD_NUMBER", "BITBUCKET_COMMIT", "BITBUCKET_REPO_SLUG", "BITBUCKET_PIPELINE_UUID"}
	inBitbucket := false
	for _, v := range bbVars {
		if val, ok := os.LookupEnv(v); ok && val != "" {
			inBitbucket = true
			break
		}
	}
	if !inBitbucket {
		return
	}
	bar := strings.Repeat("─", 70)
	log.Warn().Msg("")
	log.Warn().Msgf("%s", styles.RenderAttention(bar))
	log.Warn().Msgf("  %s", styles.RenderAttention("Bitbucket Pipelines: required configuration"))
	log.Warn().Msgf("%s", styles.RenderAttention(bar))
	log.Warn().Msg("  This build is running in Bitbucket Pipelines. The Metaplay CLI")
	log.Warn().Msg("  requires the following in your bitbucket-pipelines.yml:")
	log.Warn().Msg("")
	log.Warn().Msgf("    - %s   (per-step, required for docker buildx)", styles.RenderTechnical("runtime: { cloud: { version: 3 } }"))
	log.Warn().Msgf("    - image: %s", styles.RenderTechnical("atlassian/default-image:5"))
	log.Warn().Msg("")
	log.Warn().Msg("  To regenerate your project's bitbucket-pipelines.yml with the")
	log.Warn().Msg("  correct config, run:")
	log.Warn().Msgf("    %s", styles.RenderTechnical("metaplay init ci --provider=bitbucket"))
	log.Warn().Msg("")
	log.Warn().Msg("  Verify both are set in your pipeline config if the build above")
	log.Warn().Msgf("  failed with %s", styles.RenderTechnical("--privileged=true is not allowed"))
	log.Warn().Msg("  or any other 'docker buildx' related error.")
	log.Warn().Msg("")
	log.Warn().Msgf("  If you can't update the runtime, fall back to the legacy engine")
	log.Warn().Msgf("  with %s (deprecated, will be removed).", styles.RenderTechnical("--engine=buildkit"))
	log.Warn().Msgf("%s", styles.RenderAttention(bar))
	log.Warn().Msg("")
}
