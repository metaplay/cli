/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/metaplay/cli/pkg/testutil"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

// integrationTestCtx carries runtime state into test functions.
type integrationTestCtx struct {
	ctx                context.Context
	opts               *testIntegrationOpts
	project            *metaproj.MetaplayProject
	serverImage        string
	playwrightTsImage  string
	playwrightNetImage string
	config             *metaproj.IntegrationTestsConfig
}

type integrationTest struct {
	name        string
	displayName string
	run         func(ctx integrationTestCtx, server *testutil.BackgroundGameServer) error
}

var integrationTests = []integrationTest{
	{"bots", "Run botclient tests", func(testCtx integrationTestCtx, server *testutil.BackgroundGameServer) error {
		return testCtx.opts.runBotTests(testCtx.ctx, testCtx.project, server, testCtx.serverImage, testCtx.config)
	}},
	{"dashboard", "Run dashboard Playwright tests", func(testCtx integrationTestCtx, server *testutil.BackgroundGameServer) error {
		return testCtx.opts.runDashboardTests(testCtx.ctx, testCtx.project, server, testCtx.playwrightTsImage)
	}},
	{"system", "Run Playwright.NET system tests", func(testCtx integrationTestCtx, server *testutil.BackgroundGameServer) error {
		return testCtx.opts.runSystemTests(testCtx.ctx, testCtx.project, server, testCtx.playwrightNetImage)
	}},
}

type testIntegrationOpts struct {
	UsePositionalArgs

	extraArgs        []string
	flagSkipBuild    bool
	flagDebugNetwork bool
	flagOutputDir    string
	flagTests        []string
	flagTimeout      time.Duration
}

func init() {
	o := testIntegrationOpts{}

	args := o.Arguments()
	args.SetExtraArgs(&o.extraArgs, "Passed as-is to docker build, after the project's integrationTests.docker.buildArgs.")

	// Build the test list for the Long description from integrationTests.
	var testListLines strings.Builder
	for _, t := range integrationTests {
		fmt.Fprintf(&testListLines, "\n\t\t\t- %s: %s.", t.name, t.displayName)
	}

	cmd := &cobra.Command{
		Use:     "integration [flags] [-- EXTRA_ARGS]",
		Aliases: []string{"i"},
		Short:   "[preview] Run integration tests",
		Run:     runCommand(&o),
		Long: renderLong(&o, `
			PREVIEW: This command is currently in preview and may change in the future. If you encounter
			problems or have feedback, please file an issue at https://github.com/metaplay/cli/issues/new.

			Run Metaplay integration tests for your project.

			The tests are run within containers. The game server and test container images are first built
			and then used to run the tests.

			For each of the tests, the game server container is first started in the background and then
			the test-specific container is run against the game server.

			Tests:`+testListLines.String()+`

			The 'dashboard' test only runs for projects with a custom dashboard ('features.dashboard.useCustom'
			in metaplay-project.yaml). Without one, there are no dashboard tests to run.

			{Arguments}
		`),
		Example: renderExample(`
			# Run the full integration test pipeline
			metaplay test integration

			# Run the tests without building the images. Speeds up the run if you already built the images.
			metaplay test integration --skip-build

			# Run only the 'bots' test.
			metaplay test integration --test=bots

			# Run the 'bots' and 'dashboard' tests.
			metaplay test integration --test=bots,dashboard

			# Run with a custom timeout (e.g., 30 minutes)
			metaplay test integration --timeout=30m

			# Pass a build argument to the image builds, e.g., to skip the SDK's own unit tests.
			metaplay test integration -- --build-arg RUN_SDK_UNIT_TESTS=false
		`),
	}

	testCmd.AddCommand(cmd)

	// Flags
	flags := cmd.Flags()
	flags.BoolVar(&o.flagSkipBuild, "skip-build", false, "Skip the docker image build step (faster if you already built the images)")
	flags.BoolVar(&o.flagDebugNetwork, "debug-network", false, "[internal] Run network connectivity tests for debugging (for debugging the CLI itself)")
	flags.StringVar(&o.flagOutputDir, "output-dir", "./integration-test-output", "Directory for test output and results")
	var testNames []string
	for _, t := range integrationTests {
		testNames = append(testNames, "'"+t.name+"'")
	}
	flags.StringSliceVar(&o.flagTests, "test", nil, "Run only the specified tests, comma-separated or repeated ("+strings.Join(testNames, ", ")+")")
	flags.DurationVar(&o.flagTimeout, "timeout", 1*time.Hour, "Timeout for running tests (e.g., 30m, 1h, 2h30m). Does not apply to image builds.")
	_ = flags.MarkDeprecated("only", "use --tests instead")
}

func (o *testIntegrationOpts) Prepare(cmd *cobra.Command, args []string) error {
	if o.flagTimeout <= 0 {
		return fmt.Errorf("--timeout must be a positive duration (e.g., 30m, 1h)")
	}
	for _, name := range o.flagTests {
		if !slices.ContainsFunc(integrationTests, func(t integrationTest) bool { return t.name == name }) {
			var names []string
			for _, t := range integrationTests {
				names = append(names, t.name)
			}
			return fmt.Errorf("unknown test '%s'. Available tests: %s", name, strings.Join(names, ", "))
		}
	}
	return nil
}

// selectIntegrationTests returns the tests the user selected, or all relevant tests if none were
// selected. The dashboard tests are relevant only when the project declares a custom dashboard and
// has the SDK's sources: they run in the image of Dockerfile.server's playwright-ts-tests stage,
// which the Dockerfile of a project on the SDK's NuGet packages does not have.
func selectIntegrationTests(requested []string, usesCustomDashboard, usesSdkPackages bool) (tests []integrationTest, dashboardSkipped bool, err error) {
	for _, t := range integrationTests {
		if len(requested) > 0 && !slices.Contains(requested, t.name) {
			continue
		}
		if t.name == "dashboard" && usesSdkPackages {
			if len(requested) > 0 {
				return nil, false, clierrors.New("The project references the Metaplay SDK as NuGet packages, so it has no dashboard tests to run")
			}
			dashboardSkipped = true
			continue
		}
		// Build dashboard image only when the project has a custom dashboard.
		if t.name == "dashboard" && !usesCustomDashboard {
			if len(requested) > 0 {
				return nil, false, clierrors.New("The project does not use a custom dashboard, so it has no dashboard tests to run").
					WithSuggestion("Set up a custom dashboard with 'metaplay init dashboard', or set 'features.dashboard.useCustom' in metaplay-project.yaml if you already have one")
			}
			dashboardSkipped = true
			continue
		}
		tests = append(tests, t)
	}
	return tests, dashboardSkipped, nil
}

func (o *testIntegrationOpts) Run(cmd *cobra.Command) error {
	ctx := cmd.Context()
	// Resolve project configuration
	project, err := resolveProject()
	if err != nil {
		return fmt.Errorf("failed to resolve project: %w", err)
	}

	// Derive container image names once and pass them to phases
	projectID := strings.ToLower(project.Config.ProjectHumanID)
	serverImage := fmt.Sprintf("%s/server:test", projectID)
	pwTsImage := fmt.Sprintf("%s/playwright-ts:test", projectID)
	pwNetImage := fmt.Sprintf("%s/playwright-net:test", projectID)

	// Get integration tests config (may be nil if not specified)
	integrationTestsConfig := project.Config.IntegrationTests

	// Build the list of tests to run, filtered by --test if specified.
	tests, dashboardSkipped, err := selectIntegrationTests(o.flagTests, project.UsesCustomDashboard(), project.UsesSdkPackages())
	if err != nil {
		return err
	}
	runsTest := func(name string) bool {
		return slices.ContainsFunc(tests, func(t integrationTest) bool { return t.name == name })
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle("Run Integration Tests"))
	log.Info().Msg("")

	// Ensure Docker is available (binary + daemon)
	if err := checkDockerAvailable(ctx); err != nil {
		return err
	}

	// Check Docker version: warn if using old versions
	dockerVersionInfo, dockerUpgradeRecommended, err := checkDockerVersion(ctx)
	if err != nil {
		log.Warn().Msgf("Warning: Failed to check Docker version: %v", err)
	}

	// Resolve docker build engine for integration tests
	buildEngine := "buildkit"
	if dockerSupportsBuildx(ctx) {
		buildEngine = "buildx"
	}

	// Check that the build engine is available
	err = checkBuildEngineAvailable(ctx, buildEngine)
	if err != nil {
		return err
	}

	// Log Docker information
	dockerVersionBadge := ""
	dockerVersionStr := "unknown"
	if dockerVersionInfo == nil {
		dockerVersionBadge = styles.RenderWarning("[unable to check version]")
	} else {
		dockerVersionStr = dockerVersionInfo.Server.Version
		if dockerUpgradeRecommended {
			dockerVersionBadge = styles.RenderWarning("[version is old; upgrade recommended]")
		}
	}

	// Print information about test run.
	log.Info().Msgf("Docker version:         %s %s", styles.RenderTechnical(dockerVersionStr), dockerVersionBadge)
	log.Info().Msgf("Docker build engine:    %s", styles.RenderTechnical(buildEngine))
	log.Info().Msgf("Build container images: %s", styles.RenderTechnical(map[bool]string{true: "yes", false: "skip"}[!o.flagSkipBuild]))
	var testsToRun []string
	for _, t := range tests {
		testsToRun = append(testsToRun, t.name)
	}
	log.Info().Msgf("Tests to run:           %s", styles.RenderTechnical(strings.Join(testsToRun, ", ")))
	if dashboardSkipped {
		reason := "the project has no custom dashboard"
		if project.UsesSdkPackages() {
			reason = "the project references the SDK as NuGet packages"
		}
		log.Info().Msgf("                        %s", styles.RenderMuted(fmt.Sprintf("(skipping 'dashboard': %s)", reason)))
	}
	log.Info().Msgf("Test output directory:  %s", styles.RenderTechnical(o.flagOutputDir))
	log.Info().Msgf("Timeout:                %s", styles.RenderTechnical(o.flagTimeout.String()))

	// Create output directory for test results
	if err := os.MkdirAll(o.flagOutputDir, 0755); err != nil {
		return fmt.Errorf("failed to create output directory %s: %w", o.flagOutputDir, err)
	}

	// Build the container images first (not subject to --timeout but still
	// cancelable via Ctrl+C through cmd.Context()).
	if !o.flagSkipBuild {
		if err := o.buildDockerImages(ctx, project, serverImage, pwTsImage, pwNetImage, runsTest("dashboard"), runsTest("system"), integrationTestsConfig); err != nil {
			return fmt.Errorf("failed to build container images: %w", err)
		}
	} else {
		log.Info().Msg("")
		log.Info().Msg("Skipping container image build step due to --skip-build")
	}

	// Apply --timeout to the test phase, derived from cmd.Context() so Ctrl+C
	// still cancels.
	testRunCtx, cancel := context.WithTimeout(ctx, o.flagTimeout)
	defer cancel()

	// Build runtime context for test functions.
	testCtx := integrationTestCtx{
		ctx:                testRunCtx,
		opts:               o,
		project:            project,
		serverImage:        serverImage,
		playwrightTsImage:  pwTsImage,
		playwrightNetImage: pwNetImage,
		config:             integrationTestsConfig,
	}

	// Run all the active tests.
	for _, t := range tests {
		// Check if the timeout has been reached
		if testRunCtx.Err() != nil {
			return fmt.Errorf("test run timed out after %s", o.flagTimeout)
		}

		log.Info().Msg("")
		log.Info().Msgf("%s %s: %s", styles.RenderBright("🔷"), styles.RenderTechnical(t.name), styles.RenderBright(t.displayName))
		log.Info().Msg("")

		runFn := t.run
		if err := o.runTestCase(testRunCtx, project, serverImage, integrationTestsConfig, func(server *testutil.BackgroundGameServer) error {
			return runFn(testCtx, server)
		}); err != nil {
			return fmt.Errorf("test '%s' failed: %w", t.displayName, err)
		}

		log.Info().Msg("")
		log.Info().Msgf("%s Test %s successful", styles.RenderSuccess("✓"), styles.RenderTechnical(t.name))
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderSuccess("✅ Integration tests successfully completed"))
	return nil
}

// runTestCase starts a background game server, runs the provided test function, and then stops the server.
func (o *testIntegrationOpts) runTestCase(ctx context.Context, project *metaproj.MetaplayProject, serverImage string, integrationTestsConfig *metaproj.IntegrationTestsConfig, fn func(*testutil.BackgroundGameServer) error) error {
	// Build server options with any custom configuration
	serverOpts := testutil.GameServerOptions{
		Image:         serverImage,
		ContainerName: fmt.Sprintf("%s-test-server", project.Config.ProjectHumanID),
	}
	if integrationTestsConfig != nil && integrationTestsConfig.Server != nil {
		serverOpts.ExtraArgs = integrationTestsConfig.Server.Args
		serverOpts.ExtraEnv = integrationTestsConfig.Server.Env
	}

	// Create and start the background server for this test
	server := testutil.NewGameServer(serverOpts)

	log.Info().Msg("Starting background game server...")
	if err := server.Start(ctx); err != nil {
		return fmt.Errorf("failed to start background server: %w", err)
	}
	defer func() {
		log.Info().Msg("Shutting down background server...")
		if shutdownErr := server.Shutdown(context.Background()); shutdownErr != nil {
			log.Error().Msgf("Failed to shutdown background server: %v", shutdownErr)
		}
	}()

	log.Info().Msgf("Background server started at %s", server.BaseURL().String())

	// Optional: run network debug checks
	if o.flagDebugNetwork {
		o.debugNetworkConnectivity(ctx, project, server, serverImage)
	}

	// Execute the test function
	if err := fn(server); err != nil {
		return err
	}

	return nil
}

// runBotTests runs the botclient against the already-running server.
func (o *testIntegrationOpts) runBotTests(ctx context.Context, project *metaproj.MetaplayProject, server *testutil.BackgroundGameServer, imageName string, integrationTestsConfig *metaproj.IntegrationTestsConfig) error {
	// Build default env and merge any extra env vars
	botEnv := map[string]string{
		"METAPLAY_ENVIRONMENT_FAMILY": "Local",
	}
	if integrationTestsConfig != nil && integrationTestsConfig.BotClient != nil {
		maps.Copy(botEnv, integrationTestsConfig.BotClient.Env)
	}

	// Build default cmd and append any extra args
	botCmd := []string{
		"botclient",
		"-LogLevel=Information",
		// METAPLAY_OPTS (shared with game server)
		"--Environment:EnableKeyboardInput=false",
		"--Environment:ExitOnLogError=true",
		// Bot-specific configuration
		"--Bot:ServerHost=localhost",
		"--Bot:ServerPort=9339",
		"--Bot:EnableTls=false",
		"--Bot:CdnBaseUrl=http://localhost:5552/",
		"-ExitAfter=00:00:30",               // Run for 30 seconds (.NET TimeSpan format)
		"-MaxBots=10",                       // Spawn up to 10 bots
		"-SpawnRate=2",                      // Spawn 2 bots per second
		"-ExpectedSessionDuration=00:00:10", // Each bot session lasts ~10 seconds (.NET TimeSpan format)
	}
	if integrationTestsConfig != nil && integrationTestsConfig.BotClient != nil {
		botCmd = append(botCmd, integrationTestsConfig.BotClient.Args...)
	}

	botClientOpts := testutil.RunOnceContainerOptions{
		Image:         imageName,
		ContainerName: fmt.Sprintf("%s-test-botclient", project.Config.ProjectHumanID),
		LogPrefix:     "[botclient] ",
		Network:       fmt.Sprintf("container:%s", server.ContainerName()),
		Env:           botEnv,
		Cmd:           botCmd,
	}

	botClient := testutil.NewRunOnceContainer(botClientOpts)
	exitCode, err := botClient.Run(ctx)
	if err != nil {
		return fmt.Errorf("botclient failed to run: %w", err)
	}

	if exitCode != 0 {
		return fmt.Errorf("botclient exited with non-zero code: %d", exitCode)
	}

	return nil
}

// runDashboardTests runs the Playwright TypeScript tests against the dashboard.
func (o *testIntegrationOpts) runDashboardTests(ctx context.Context, project *metaproj.MetaplayProject, server *testutil.BackgroundGameServer, imageName string) error {
	// Create output directory for dashboard test results.
	resultsDir := filepath.ToSlash(filepath.Join(o.flagOutputDir, "dashboard"))
	if err := os.MkdirAll(resultsDir, 0755); err != nil {
		return fmt.Errorf("failed to create output directory %s: %w", resultsDir, err)
	}

	// Convert to absolute path for Docker volume mount
	absResultsDir, err := filepath.Abs(resultsDir)
	if err != nil {
		return fmt.Errorf("failed to get absolute path for %s: %w", resultsDir, err)
	}
	// Convert to forward slashes for Docker compatibility
	absResultsDir = filepath.ToSlash(absResultsDir)

	playwrightOpts := testutil.RunOnceContainerOptions{
		Image:         imageName,
		ContainerName: fmt.Sprintf("%s-test-playwright-ts", project.Config.ProjectHumanID),
		LogPrefix:     "[playwright-ts] ",
		Network:       fmt.Sprintf("container:%s", server.ContainerName()),
		Env: map[string]string{
			"DASHBOARD_BASE_URL": "http://localhost:5550",
			"CI":                 "true",
			"OUTPUT_DIRECTORY":   "/PlaywrightOutput",
		},
		Mounts: []string{
			fmt.Sprintf("%s:/PlaywrightOutput", absResultsDir),
		},
	}

	// Run the Playwright tests container.
	playwright := testutil.NewRunOnceContainer(playwrightOpts)
	exitCode, err := playwright.Run(ctx)
	if err != nil {
		return fmt.Errorf("playwright tests failed to run: %w", err)
	}

	if exitCode != 0 {
		return fmt.Errorf("playwright tests failed with exit code: %d", exitCode)
	}

	return nil
}

// runSystemTests runs the Playwright .NET tests for system testing.
func (o *testIntegrationOpts) runSystemTests(ctx context.Context, project *metaproj.MetaplayProject, server *testutil.BackgroundGameServer, imageName string) error {
	// Create output directory for system test results.
	resultsDir := filepath.ToSlash(filepath.Join(o.flagOutputDir, "system"))
	if err := os.MkdirAll(resultsDir, 0755); err != nil {
		return fmt.Errorf("failed to create output directory %s: %w", resultsDir, err)
	}

	// Convert to absolute path for Docker volume mount
	absResultsDir, err := filepath.Abs(resultsDir)
	if err != nil {
		return fmt.Errorf("failed to get absolute path for %s: %w", resultsDir, err)
	}
	// Convert to forward slashes for Docker compatibility
	absResultsDir = filepath.ToSlash(absResultsDir)

	playwrightOpts := testutil.RunOnceContainerOptions{
		Image:         imageName,
		ContainerName: fmt.Sprintf("%s-test-playwright-net", project.Config.ProjectHumanID),
		LogPrefix:     "[playwright-net] ",
		Network:       fmt.Sprintf("container:%s", server.ContainerName()),
		Env: map[string]string{
			"DASHBOARD_BASE_URL": "http://localhost:5550",
			"OUTPUT_DIRECTORY":   "/PlaywrightOutput",
		},
		Mounts: []string{
			fmt.Sprintf("%s:/PlaywrightOutput", absResultsDir),
		},
	}

	// Run the Playwright .NET tests container.
	playwright := testutil.NewRunOnceContainer(playwrightOpts)
	exitCode, err := playwright.Run(ctx)
	if err != nil {
		return fmt.Errorf("playwright system tests failed to run: %w", err)
	}

	if exitCode != 0 {
		return fmt.Errorf("playwright system tests failed with exit code: %d", exitCode)
	}

	return nil
}

// debugNetworkConnectivity runs network tests to help diagnose connectivity issues to the game server container.
// These tests are run in containers to simulate the same networking as the other test containers will use.
func (o *testIntegrationOpts) debugNetworkConnectivity(ctx context.Context, project *metaproj.MetaplayProject, server *testutil.BackgroundGameServer, serverImage string) {
	// Test 1: Check if we can resolve localhost from within the botclient container network
	log.Info().Msg("Test 1: DNS resolution test")
	dnsTestOpts := testutil.RunOnceContainerOptions{
		Image:         serverImage,
		ContainerName: fmt.Sprintf("%s-test-dns", project.Config.ProjectHumanID),
		LogPrefix:     "[dns-test] ",
		Network:       fmt.Sprintf("container:%s", server.ContainerName()),
		Cmd:           []string{"nslookup", "localhost"},
	}
	dnsTest := testutil.NewRunOnceContainer(dnsTestOpts)
	if exitCode, err := dnsTest.Run(ctx); err != nil {
		log.Warn().Msgf("DNS test failed to run: %v", err)
	} else if exitCode != 0 {
		log.Warn().Msgf("DNS test failed with exit code: %d", exitCode)
	} else {
		log.Info().Msg("DNS test passed")
	}

	// Test 2: Check if port 9339 is listening
	log.Info().Msg("Test 2: Port connectivity test")
	portTestOpts := testutil.RunOnceContainerOptions{
		Image:         serverImage,
		ContainerName: fmt.Sprintf("%s-test-port", project.Config.ProjectHumanID),
		LogPrefix:     "[port-test] ",
		Network:       fmt.Sprintf("container:%s", server.ContainerName()),
		Cmd:           []string{"netstat", "-tuln"},
	}
	portTest := testutil.NewRunOnceContainer(portTestOpts)
	if exitCode, err := portTest.Run(ctx); err != nil {
		log.Warn().Msgf("Port test failed to run: %v", err)
	} else if exitCode != 0 {
		log.Warn().Msgf("Port test failed with exit code: %d", exitCode)
	} else {
		log.Info().Msg("Port test completed - check logs for port 9339")
	}

	// Test 3: Try to connect to the game server port directly
	log.Info().Msg("Test 3: Direct connection test")
	connectTestOpts := testutil.RunOnceContainerOptions{
		Image:         serverImage,
		ContainerName: fmt.Sprintf("%s-test-connect", project.Config.ProjectHumanID),
		LogPrefix:     "[connect-test] ",
		Network:       fmt.Sprintf("container:%s", server.ContainerName()),
		Cmd:           []string{"timeout", "5", "telnet", "localhost", "9339"},
	}
	connectTest := testutil.NewRunOnceContainer(connectTestOpts)
	if exitCode, err := connectTest.Run(ctx); err != nil {
		log.Warn().Msgf("Connection test failed to run: %v", err)
	} else {
		log.Info().Msgf("Connection test completed with exit code: %d", exitCode)
	}

	// Test 4: Check what processes are running in the server container
	log.Info().Msg("Test 4: Process list test")
	psTestOpts := testutil.RunOnceContainerOptions{
		Image:         serverImage,
		ContainerName: fmt.Sprintf("%s-test-ps", project.Config.ProjectHumanID),
		LogPrefix:     "[ps-test] ",
		Network:       fmt.Sprintf("container:%s", server.ContainerName()),
		Cmd:           []string{"ps", "aux"},
	}
	psTest := testutil.NewRunOnceContainer(psTestOpts)
	if exitCode, err := psTest.Run(ctx); err != nil {
		log.Warn().Msgf("Process test failed to run: %v", err)
	} else if exitCode != 0 {
		log.Warn().Msgf("Process test failed with exit code: %d", exitCode)
	} else {
		log.Info().Msg("Process test completed - check logs for gameserver process")
	}
}

// buildDockerImages builds the server image and the requested Playwright test images for integration
// tests.
// Note: Docker builds are not subject to the --timeout flag as cancelling them mid-build
// is complex and unreliable. Builds are typically fast when cached.
func (o *testIntegrationOpts) buildDockerImages(ctx context.Context, project *metaproj.MetaplayProject, serverImage, pwTsImage, pwNetImage string, buildPlaywrightTs, buildPlaywrightNet bool, integrationTestsConfig *metaproj.IntegrationTestsConfig) error {
	// Determine build engine
	// \todo allow specifying this with a flag?
	buildEngine := "buildkit"
	if dockerSupportsBuildx(ctx) {
		buildEngine = "buildx"
	}

	// Get extra docker build args from config, followed by those from the command line
	var extraBuildArgs []string
	if integrationTestsConfig != nil && integrationTestsConfig.Docker != nil {
		extraBuildArgs = integrationTestsConfig.Docker.BuildArgs
	}
	extraBuildArgs = slices.Concat(extraBuildArgs, o.extraArgs)

	// Common build parameters
	commonParams := buildDockerImageParams{
		project:     project,
		buildEngine: buildEngine,
		platforms:   []string{}, // Use architecture of host machine
		commitID:    "test",
		buildNumber: "test",
		extraArgs:   extraBuildArgs,
	}

	// Build server image
	log.Info().Msg("")
	log.Info().Msg(styles.RenderBright("🔷 Build server image"))
	serverParams := commonParams
	serverParams.imageName = serverImage
	if err := buildDockerImage(ctx, serverParams); err != nil {
		return fmt.Errorf("failed to build server image: %w", err)
	}

	// Build Playwright TS core test runner image (target playwright-ts-tests)
	if buildPlaywrightTs {
		log.Info().Msg("")
		log.Info().Msg(styles.RenderBright("🔷 Build Playwright (TypeScript) test image"))
		pwTsParams := commonParams
		pwTsParams.imageName = pwTsImage
		pwTsParams.target = "playwright-ts-tests"
		if err := buildDockerImage(ctx, pwTsParams); err != nil {
			return fmt.Errorf("failed to build playwright-ts image: %w", err)
		}
	}

	// Build Playwright.NET test runner image (target playwright-net-tests)
	if buildPlaywrightNet {
		log.Info().Msg("")
		log.Info().Msg(styles.RenderBright("🔷 Build Playwright.NET test image"))
		pwNetParams := commonParams
		pwNetParams.imageName = pwNetImage
		pwNetParams.target = "playwright-net-tests"
		if err := buildDockerImage(ctx, pwNetParams); err != nil {
			return fmt.Errorf("failed to build playwright-net image: %w", err)
		}
	}

	return nil
}

// dockerSupportsBuildx returns true if docker buildx is available.
func dockerSupportsBuildx(ctx context.Context) bool {
	return runCommandAndDiscardOutput(ctx, "docker", "buildx", "version") == nil
}
