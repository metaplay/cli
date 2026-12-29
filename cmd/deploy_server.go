/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/dustin/go-humanize"
	"github.com/hashicorp/go-version"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/envapi"
	"github.com/metaplay/cli/pkg/helmutil"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	rcommon "helm.sh/helm/v4/pkg/release/common"
)

const metaplayGameServerChartName = "metaplay-gameserver"

// Deploy a game server to the target environment with specified docker image version.
type deployGameServerOpts struct {
	UsePositionalArgs

	argEnvironment          string
	argImageNameTag         string
	extraArgs               []string
	flagHelmReleaseName     string
	flagHelmChartLocalPath  string
	flagHelmChartRepository string
	flagHelmChartVersion    string
	flagHelmValuesPaths     []string
	flagDryRun              bool
	flagBuild               bool
	buildFlags              serverImageBuildFlags
	helmSetValues           map[string]any // Parsed from extraArgs in Prepare.
	imageFromList           bool           // argImageNameTag came from the local images listed by Run, not from the user.
}

// deployTokenValidity is how long the access token taken after a --build must
// stay valid: the StackAPI client keeps it through the push, the Helm install
// and the readiness wait.
const deployTokenValidity = 30 * time.Minute

func init() {
	o := deployGameServerOpts{}

	args := o.Arguments()
	args.AddStringArgumentOpt(&o.argEnvironment, "ENVIRONMENT", "Target environment name or id, eg, 'lovely-wombats-build-nimbly'.")
	args.AddStringArgumentOpt(&o.argImageNameTag, "[IMAGE:]TAG", "Docker image name and tag, eg, 'mygame:20260601-153000-1a27c25' or '20260601-153000-1a27c25'.")
	args.SetExtraArgs(&o.extraArgs, "Passed as-is to Helm.")

	cmd := &cobra.Command{
		Use:     "server ENVIRONMENT [IMAGE:]TAG [flags] [-- EXTRA_ARGS]",
		Aliases: []string{"srv"},
		Short:   "Deploy a server image into the target environment",
		Run:     runCommand(&o),
		Long: renderLong(&o, `
			Deploy a game server into a cloud environment using the specified docker image version.

			After deploying the server image, various checks are run against the deployment to
			help diagnose any potential issues:
			- All expected pods are present, healthy, and ready.
			- Client-facing domain name resolves correctly.
			- Game server responds to client traffic.
			- Admin domain name resolves correctly.
			- Admin endpoint responds with a success code.

			When a full docker image tag is specified (eg, 'mygame:20260601-153000-1a27c25'), the
			image is first pushed to the environment's registry. If only a tag is specified (eg,
			'20260601-153000-1a27c25'), the image is assumed to be present in the remote registry
			already.

			With --build, the server image is first built from the project, as with 'metaplay build
			image', and then pushed and deployed. The environment, login, and Helm chart are checked
			before the build starts. The image is tagged automatically, so no image argument is
			accepted. Any EXTRA_ARGS are still passed to Helm: to pass extra arguments to docker
			build, use 'metaplay build image' and deploy the image separately.

			When no image is given, an interactive list offers the project's local images and
			an entry to build a new image, which works as --build.

			{Arguments}

			Related commands:
			- 'metaplay build image ...' to build the docker image.
			- 'metaplay image push ...' to push the built image to the environment.
			- 'metaplay debug logs ...' to view logs from the deployed server.
			- 'metaplay debug shell ...' to start a shell on a running server pod.
		`),
		Example: renderExample(`
			# Push the local image and deploy to the environment nimbly.
			metaplay deploy server nimbly mygame:20260601-153000-1a27c25

			# Deploy an image that has already been pushed into the environment.
			metaplay deploy server nimbly 20260601-153000-1a27c25

			# Deploy the latest locally built image for this project.
			metaplay deploy server nimbly latest-local

			# Build the server image from the project, then push and deploy it to nimbly.
			metaplay deploy server nimbly --build

			# Build and deploy, choosing the environment interactively.
			metaplay deploy server --build

			# Pass extra arguments to Helm.
			metaplay deploy server nimbly mygame:20260601-153000-1a27c25 -- --set-string config.image.pullPolicy=Always

			# Use Helm chart from the local disk.
			metaplay deploy server nimbly mygame:20260601-153000-1a27c25 --local-chart-path=/path/to/metaplay-gameserver

			# Override the Helm chart repository and version.
			metaplay deploy server nimbly mygame:20260601-153000-1a27c25 --helm-chart-repo=https://custom-repo.domain.com --helm-chart-version=0.7.0

			# Override the Helm release name.
			metaplay deploy server nimbly mygame:20260601-153000-1a27c25 --helm-release-name=my-release-name
		`),
	}
	deployCmd.AddCommand(cmd)

	flags := cmd.Flags()
	flags.StringVar(&o.flagHelmReleaseName, "helm-release-name", "", "Helm release name to use for the game server deployment (default to '<environmentID>-gameserver')")
	flags.StringVar(&o.flagHelmChartLocalPath, "local-chart-path", "", "Path to a local version of the metaplay-gameserver chart (repository and version are ignored if this is set)")
	flags.StringVar(&o.flagHelmChartRepository, "helm-chart-repo", "", "Override for Helm chart repository to use for the metaplay-gameserver chart")
	flags.StringVar(&o.flagHelmChartVersion, "helm-chart-version", "", "Override for Helm chart version to use, eg, '0.7.0'")
	flags.StringArrayVarP(&o.flagHelmValuesPaths, "values", "f", nil, "Path to a Helm values file, relative to the current directory, to use in place of the environment's serverValuesFile in metaplay-project.yaml, e.g., 'Backend/Deployments/develop-server.yaml' (repeatable, the later overriding the earlier)")
	flags.BoolVar(&o.flagDryRun, "dry-run", false, "Show what would be deployed without actually performing the deployment (with --build, the image is not built)")
	flags.BoolVar(&o.flagBuild, "build", false, "Build the server image from the project before deploying it, instead of deploying an existing image")
	addServerImageBuildFlags(flags, &o.buildFlags)
}

func (o *deployGameServerOpts) Prepare(cmd *cobra.Command, args []string) error {
	if err := validateDeployBuildFlags(o.flagBuild, o.argImageNameTag, o.buildFlags, cmd.Flags()); err != nil {
		return err
	}

	// Parse extra Helm arguments (--set, --set-string) before any slow step.
	helmSetValues, err := helmutil.ParseHelmExtraArgs(o.extraArgs)
	if err != nil {
		return err
	}
	o.helmSetValues = helmSetValues

	// Refuse a local chart that is not the game server chart, and a chart
	// repository or values files the project config would refuse in their
	// place, before Run resolves the environment, which may ask to log in first.
	if err := validateLocalChartPath(o.flagHelmChartLocalPath, metaplayGameServerChartName); err != nil {
		return err
	}
	if err := validateChartRepository(o.flagHelmChartRepository); err != nil {
		return err
	}
	return validateValuesPaths(o.flagHelmValuesPaths)
}

func (o *deployGameServerOpts) Run(cmd *cobra.Command) error {
	// Try to resolve the project & auth provider.
	project, err := resolveProject()
	if err != nil {
		return err
	}

	// Resolve project and environment.
	envConfig, tokenSet, err := resolveEnvironment(cmd.Context(), project, o.argEnvironment)
	if err != nil {
		return err
	}

	// Create TargetEnvironment.
	targetEnv := envapi.NewTargetEnvironment(tokenSet, envConfig.StackDomain, envConfig.HumanID)

	// Resolve Helm chart version constraints. A local chart was validated in
	// Prepare and is used as-is.
	var chartVersionConstraints version.Constraints = nil
	if o.flagHelmChartLocalPath == "" {
		// Resolve Helm chart version to use, either from config file or command line override
		helmChartVersion := project.Config.ServerChartVersion
		if o.flagHelmChartVersion != "" {
			helmChartVersion = o.flagHelmChartVersion
		}

		if helmChartVersion == "latest-prerelease" {
			// Accept any version
		} else {
			// Parse Helm chart semver range.
			chartVersionConstraints, err = version.NewConstraint(helmChartVersion)
			if err != nil {
				return fmt.Errorf("invalid Helm chart version: %w", err)
			}
			log.Debug().Msgf("Accepted Helm chart semver constraints: %v", chartVersionConstraints)
		}
	}

	// Resolve where the environment's images live, and a credential for them.
	// The chart is told this repository; a push resolves again right before
	// it goes, and is held to the same one.
	imageRepository, err := targetEnv.ResolveImageRepository()
	if err != nil {
		return err
	}

	// Without an image or --build, let the user choose a local image or a new build.
	if !o.flagBuild && o.argImageNameTag == "" {
		selectedImage, buildNew, err := selectDockerImageInteractively(cmd.Context(), "Select Image to Deploy", project.Config.ProjectHumanID, true)
		if err != nil {
			return err
		}
		if buildNew {
			o.flagBuild = true
		} else {
			o.argImageNameTag = selectedImage.RepoTag
			o.imageFromList = true
		}
	}

	// With --build, resolve the image to build and check Docker now, so that a
	// missing tool fails before the deploy checks. The build itself runs later.
	var build *serverImageBuild
	if o.flagBuild {
		build, err = prepareServerImageBuild(cmd.Context(), project, "<projectID>:<autotag>", o.buildFlags, nil)
		if err != nil {
			return err
		}
		o.argImageNameTag = build.params.imageName
	}

	if o.argImageNameTag == "latest-local" {
		if err := o.resolveLatestLocalImage(cmd.Context(), project.Config.ProjectHumanID); err != nil {
			return err
		}
	}

	// Resolve image tag and metadata. An image built with --build is resolved after the build.
	useLocalImage := strings.Contains(o.argImageNameTag, ":")
	var imageTag string
	var imageInfo *envapi.MetaplayImageInfo
	if build == nil {
		imageTag, imageInfo, err = o.resolveDeployImage(cmd.Context(), imageRepository)
		if err != nil {
			return err
		}
	}

	// Resolve Helm chart to use (local or remote).
	var helmChartPath string
	var useHelmChartVersion string
	if o.flagHelmChartLocalPath != "" {
		// Use local Helm chart directly.
		helmChartPath = o.flagHelmChartLocalPath
		useHelmChartVersion = "local"
	} else {
		// Determine the Helm chart repo and version to use.
		helmChartRepo := helmChartRepository(o.flagHelmChartRepository, project.Config.HelmChartRepository)
		minChartVersion, _ := version.NewVersion("0.7.0")
		useHelmChartVersion, err = helmutil.ResolveBestMatchingHelmVersion(helmChartRepo, metaplayGameServerChartName, minChartVersion, chartVersionConstraints)
		helmChartPath = helmutil.GetHelmChartPath(helmChartRepo, metaplayGameServerChartName, useHelmChartVersion)
		if err != nil {
			return err
		}
	}
	log.Debug().Msgf("Helm chart path: %s", helmChartPath)

	// Resolve Helm values file paths, relative to the current directory.
	valuesFiles := helmValuesFiles(o.flagHelmValuesPaths, project.GetServerValuesFiles(envConfig))

	// For Metaplay-managed environments, check that the local env config (from metaplay-project.yaml)
	// matches the one from portal.
	if envConfig.HostingType == portalapi.HostingTypeMetaplayHosted {
		portalClient := portalapi.NewClient(targetEnv.TokenSet)

		// Fetch info from the portal.
		portalInfo, err := portalClient.FetchEnvironmentInfoByHumanID(envConfig.HumanID, envConfig.StackDomain)
		if err != nil {
			return err
		}

		// Environment type (prod, staging, development) must match that in the portal.
		// Otherwise, the game server will be using wrong environment type-specific defaults.
		if envConfig.Type != portalInfo.Type {
			return clierrors.Newf("Environment type mismatch: local config has '%s', portal has '%s'", envConfig.Type, portalInfo.Type).
				WithSuggestion("Run 'metaplay update project-environments' to sync with portal")
		}
	}

	envFamily, err := envConfig.GetEnvironmentFamily()
	if err != nil {
		return err
	}
	runtimeOptionsFile, err := envConfig.GetEnvironmentSpecificRuntimeOptionsFile()
	if err != nil {
		return err
	}

	// With --build, build the image now that the checks above have passed. The
	// Kubernetes client is created after the build, as its credential is short-lived.
	if build != nil {
		if o.flagDryRun {
			log.Info().Msg(styles.RenderMuted("Dry-run mode: skipping image build"))
			imageTag, err = extractDockerImageTag(o.argImageNameTag)
			if err != nil {
				return err
			}
			imageInfo = &envapi.MetaplayImageInfo{
				SdkVersion:  build.sdkVersion,
				CommitID:    build.params.commitID,
				BuildNumber: build.params.buildNumber,
			}
		} else {
			log.Info().Msg("")
			log.Info().Msg(styles.RenderTitle("Build Docker Image"))
			log.Info().Msg("")
			if err := build.run(cmd.Context()); err != nil {
				return err
			}
			imageTag, imageInfo, err = o.resolveDeployImage(cmd.Context(), imageRepository)
			if err != nil {
				return err
			}

			// The StackAPI client keeps the token it was created with, which may
			// have expired during the build: take one valid for the rest of the deploy.
			authProvider, err := getAuthProvider(project, envConfig.AuthProvider)
			if err != nil {
				return err
			}
			tokenSet, err = tui.RequireLoggedInValidFor(cmd.Context(), authProvider, deployTokenValidity)
			if err != nil {
				return err
			}
			targetEnv = envapi.NewTargetEnvironment(tokenSet, envConfig.StackDomain, envConfig.HumanID)
		}
	}

	// Create a Kubernetes client.
	kubeCli, err := targetEnv.GetPrimaryKubeClient()
	if err != nil {
		return err
	}

	// Configure Helm.
	actionConfig, err := helmutil.NewActionConfig(kubeCli.KubeConfig, envConfig.GetKubernetesNamespace())
	if err != nil {
		return fmt.Errorf("failed to initialize Helm config: %w", err)
	}

	// Determine if there's an existing release deployed.
	existingRelease, err := helmutil.GetExistingRelease(actionConfig, metaplayGameServerChartName)
	if err != nil {
		return err
	}

	// If migrating from chart version <0.8.0 to >=0.8.0, uninstall the old release first to avoid the
	// old and new operators from modifying the same resources.
	uninstallExisting := false
	if existingRelease != nil && existingRelease.Chart != nil && existingRelease.Chart.Metadata != nil {
		log.Debug().Msgf("Existing Helm release '%s' found with chart version %s", existingRelease.Name, existingRelease.Chart.Metadata.Version)

		uninstallExisting, err = mustUninstallExistingRelease(existingRelease.Chart.Metadata.Version, useHelmChartVersion)
		if err != nil {
			return err
		}
	}

	// Default shard config based on environment type.
	// \todo Auto-detect these from the infrastructure.
	var shardsConfig []map[string]any
	if envConfig.Type == portalapi.EnvironmentTypeProduction || envConfig.Type == portalapi.EnvironmentTypeStaging {
		shardsConfig = []map[string]any{
			{
				"name":      "all",
				"singleton": true,
				"requests": map[string]any{
					"cpu":    "1000m",
					"memory": "2000M",
				},
			},
		}
	} else {
		shardsConfig = []map[string]any{
			{
				"name":      "all",
				"singleton": true,
				"requests": map[string]any{
					"cpu":    "250m",
					"memory": "500Mi",
				},
			},
		}
	}

	// Convert shardConfig to []any to avoid JSON schema validation type errors.
	// This happens because Helm, or https://github.com/santhosh-tekuri/jsonschema where the inputs are validated,
	// doesn't allow []map[string]any. Its typeOf() function only accepts `[]any` as array types, not other types
	// of arrays, like []map[string]any.
	// Bug report in Helm: https://github.com/helm/helm/issues/31148 -- if the issue gets fixed, this code can be removed.
	untypedShardsConfig := make([]any, len(shardsConfig))
	for i, v := range shardsConfig {
		untypedShardsConfig[i] = v
	}

	// Default Helm values. The user Helm values files are applied on top so
	// all these values can be overridden by the user.
	// \todo check for the existence of the runtime options files
	helmDefaultValues := map[string]any{
		"environment":       envConfig.Name,
		"environmentFamily": envFamily,
		"config": map[string]any{
			"files": []any{
				"./Config/Options.base.yaml",
				runtimeOptionsFile,
			},
		},
		"tenant": map[string]any{
			"discoveryEnabled": true,
		},
		"sdk": map[string]any{
			"version": imageInfo.SdkVersion,
		},
		"shards": untypedShardsConfig,
	}
	helmRequiredValues := map[string]any{
		"image": map[string]any{
			"tag":        imageTag,
			"repository": imageRepository.QualifiedRepository,
		},
	}

	// Resolve Helm release name. If not specified, default to:
	// - Earlier name if a deployment already exists.
	// - '<environmentID>-gameserver' otherwise.
	helmReleaseName := o.flagHelmReleaseName
	helmReleaseNameBadge := ""
	if helmReleaseName == "" {
		if existingRelease != nil {
			helmReleaseName = existingRelease.Name
			if uninstallExisting {
				helmReleaseNameBadge = styles.RenderMuted("[uninstall existing]")
			} else {
				helmReleaseNameBadge = styles.RenderMuted("[update existing]")
			}
		} else {
			helmReleaseName = fmt.Sprintf("%s-gameserver", envConfig.HumanID)
			helmReleaseNameBadge = styles.RenderMuted("[default]")
		}
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle("Deploy Game Server to Cloud"))
	log.Info().Msg("")

	// Show info.
	log.Info().Msgf("Target environment:")
	log.Info().Msgf("  Name:               %s", styles.RenderTechnical(envConfig.Name))
	log.Info().Msgf("  ID:                 %s", styles.RenderTechnical(envConfig.HumanID))
	log.Info().Msgf("  Type:               %s", styles.RenderTechnical(string(envConfig.Type)))
	log.Info().Msgf("  Stack domain:       %s", styles.RenderTechnical(envConfig.StackDomain))
	log.Info().Msg("")
	log.Info().Msgf("Build information:")
	if useLocalImage {
		log.Info().Msgf("  Image name:         %s", styles.RenderTechnical(o.argImageNameTag))
	} else {
		log.Info().Msgf("  Image name:         %s", styles.RenderTechnical(imageRepository.Reference(imageTag)))
	}
	log.Info().Msgf("  Build number:       %s", styles.RenderTechnical(imageInfo.BuildNumber))
	log.Info().Msgf("  Commit ID:          %s", styles.RenderTechnical(imageInfo.CommitID))
	if build != nil && o.flagDryRun {
		log.Info().Msgf("  Created:            %s", styles.RenderMuted("not built (dry-run)"))
	} else {
		log.Info().Msgf("  Created:            %s", styles.RenderTechnical(humanize.Time(imageInfo.CreatedTime)))
	}
	log.Info().Msgf("  Metaplay SDK:       %s", styles.RenderTechnical(imageInfo.SdkVersion))
	log.Info().Msg("")
	log.Info().Msgf("Deployment info:")
	if o.flagHelmChartLocalPath != "" {
		log.Info().Msgf("  Helm chart path:    %s", styles.RenderTechnical(helmChartPath))
	} else {
		log.Info().Msgf("  Helm chart version: %s", styles.RenderTechnical(useHelmChartVersion))
	}
	log.Info().Msgf("  Helm release name:  %s %s", styles.RenderTechnical(helmReleaseName), helmReleaseNameBadge)
	if len(valuesFiles) > 0 {
		log.Info().Msgf("  Helm values files:  %s", styles.RenderTechnical(strings.Join(valuesFiles, ", ")))
	}
	// \todo list of runtime options files
	// Show current Helm release info if it exists.
	if existingRelease != nil {
		log.Info().Msg("")
		log.Info().Msg("Existing deployment:")
		if existingRelease.Chart != nil && existingRelease.Chart.Metadata != nil {
			log.Info().Msgf("  %-19s %s", "Chart version:", styles.RenderTechnical(existingRelease.Chart.Metadata.Version))
		}
		log.Info().Msgf("  %-19s %s", "Status:", styles.RenderTechnical(existingRelease.Info.Status.String()))
		log.Info().Msgf("  %-19s %s", "Revision:", styles.RenderTechnical(fmt.Sprintf("%d", existingRelease.Version)))
		lastDeployedAt := "Unknown"
		if !existingRelease.Info.LastDeployed.IsZero() {
			lastDeployedAt = humanize.Time(existingRelease.Info.LastDeployed)
		}
		log.Info().Msgf("  %-19s %s", "Last Deployed:", styles.RenderTechnical(lastDeployedAt))
	}
	log.Info().Msg("")

	// Check if the existing release is in some kind of pending state
	uninstallExistingRelease := false
	if existingRelease != nil {
		releaseStatus := existingRelease.Info.Status
		if releaseStatus == rcommon.StatusUninstalling {
			return clierrors.New("Cannot deploy: existing Helm release is in state 'uninstalling'").
				WithSuggestion("Wait for the uninstall to complete, or manually remove with 'metaplay remove server'")
		} else if releaseStatus.IsPending() {
			log.Warn().Msgf("Helm release is in pending state '%s', previous release will be removed before deploying the new version", releaseStatus)
			uninstallExistingRelease = true
		}
		log.Debug().Msgf("Existing Helm release info: %+v", existingRelease.Info)
	}

	// If dry-run mode, stop here.
	if o.flagDryRun {
		log.Info().Msg(styles.RenderMuted("Dry-run mode: skipping deployment"))
		return nil
	}

	// Use TaskRunner to visualize progress.
	taskRunner := tui.NewTaskRunner()

	// If using local image, add task to push it.
	if useLocalImage {
		taskRunner.AddTask("Push docker image to environment repository", func(output *tui.TaskOutput) error {
			// Refreshed here, since the credential resolved above may have
			// expired while the deploy waited at the image picker.
			pushTo, err := targetEnv.RefreshImageRepository(imageRepository)
			if err != nil {
				return err
			}
			_, err = pushDockerImage(cmd.Context(), output, o.argImageNameTag, pushTo)
			return o.explainImageError(err)
		})
	}

	// Whether a task below has uninstalled the existing release, or tried to
	uninstalled := false

	// If there's a pending release, uninstall it first.
	if uninstallExistingRelease {
		taskRunner.AddTask("Uninstall existing Helm release", func(output *tui.TaskOutput) error {
			output.SetHeaderLines([]string{
				fmt.Sprintf("Release status: %s", existingRelease.Info.Status),
			})
			err := helmutil.UninstallRelease(actionConfig, existingRelease)
			if err != nil {
				return fmt.Errorf("failed to uninstall Helm release %s: %w", existingRelease.Name, err)
			}
			existingRelease = nil // Mark as uninstalled, so deploy doesn't try to upgrade
			uninstalled = true
			return nil
		})
	}

	// If migrating from old operator to new operator, uninstall the old release first.
	if uninstallExisting {
		taskRunner.AddTask("Uninstall existing game server", func(output *tui.TaskOutput) error {
			// Already uninstalled by the task above if the release was stuck in a pending state.
			if existingRelease == nil {
				return nil
			}
			err := helmutil.UninstallRelease(actionConfig, existingRelease)
			existingRelease = nil // Mark as uninstalled, so deploy doesn't try to upgrade
			uninstalled = true
			return err
		})
	}

	// Figure out whether the values file JSON schema can be validated:
	// - v0.9+ (including v1.x+, v0.10.x+, and prereleases) can be validated.
	// - v0.8.1+ (including prereleases) can be validated, but v0.8.0 cannot.
	// - v0.7.x and earlier cannot be validated.
	// - Local charts are validated (we assume recent versions are used).
	validateJsonSchema := false
	if useHelmChartVersion != "local" {
		chartVersion, err := semver.NewVersion(useHelmChartVersion)
		if err != nil {
			log.Warn().Err(err).Msgf("Failed to parse Helm chart version '%s', skipping schema validation", useHelmChartVersion)
			validateJsonSchema = false
		} else {
			major := chartVersion.Major()
			minor := chartVersion.Minor()
			patch := chartVersion.Patch()

			if major >= 1 || (major == 0 && minor >= 9) {
				// v0.9 and later can be validated (including v0.10.x, v1.x.x and later, and v0.9.x-pre versions)
				validateJsonSchema = true
			} else if major == 0 && minor == 8 {
				// For v0.8 series: don't validate for v0.8.0, but do validate for >=v0.8.1 (including pre releases)
				if patch == 0 {
					// Exactly v0.8.0 cannot be validated
					validateJsonSchema = false
				} else {
					// v0.8.1+ (including prereleases) can be validated
					validateJsonSchema = true
				}
			} else {
				// v0.7 and earlier cannot be validated
				log.Warn().Msgf("Helm chart version '%s' is below minimum supported version, skipping schema validation", useHelmChartVersion)
				validateJsonSchema = false
			}

			log.Debug().Msgf("Helm chart version '%s': schema validation %s", useHelmChartVersion,
				map[bool]string{true: "enabled", false: "disabled"}[validateJsonSchema])
		}
	} else {
		// For local charts, we assume recent versions, and enable validation.
		// \todo Add flag for disabling this, if needed.
		log.Debug().Msg("Using local Helm chart, enable schema validation")
		validateJsonSchema = true
	}

	// Install or upgrade the Helm chart. Record the game server's state just before, so
	// the readiness wait can tell this deploy's pods from the earlier ones.
	deployBaseline := &envapi.DeployBaseline{}
	taskRunner.AddTask("Deploy game server using Helm", func(output *tui.TaskOutput) error {
		// An interrupt while the chart loads stops the deploy before it changes anything. Not after
		// an uninstall: stopping then would leave the environment without a game server.
		ctx := cmd.Context()
		if uninstalled {
			ctx = context.WithoutCancel(ctx)
		}
		// The deploy does not need the baseline, so continue without it on failure.
		if err := targetEnv.CaptureDeployBaseline(ctx, deployBaseline); err != nil && ctx.Err() == nil {
			output.AppendLinef("Warning: Could not record the game server's state before the deploy, continuing without it: %v", err)
			output.AppendLinef("A server that was failing before the deploy may now fail the readiness wait before it is replaced.")
		}
		_, err := helmutil.HelmUpgradeOrInstall(
			ctx,
			output,
			actionConfig,
			existingRelease,
			envConfig.GetKubernetesNamespace(),
			helmReleaseName,
			helmChartPath,
			useHelmChartVersion,
			valuesFiles,
			helmDefaultValues,
			o.helmSetValues,
			helmRequiredValues,
			5*time.Minute,
			validateJsonSchema,
			nil)
		return err
	})

	// Validate the game server status.
	err = targetEnv.WaitForServerToBeReady(cmd.Context(), taskRunner, deployBaseline)
	if err != nil {
		return err
	}

	// Run the tasks.
	if err = taskRunner.Run(cmd.Context()); err != nil {
		return err
	}

	log.Info().Msg(styles.RenderSuccess("✅ Game server successfully deployed!"))
	return nil
}

// resolveLatestLocalImage sets the image to deploy to the project's most recently built local image.
func (o *deployGameServerOpts) resolveLatestLocalImage(ctx context.Context, projectHumanID string) error {
	// Resolve the local docker images matching project human ID.
	localImages, err := envapi.ReadLocalDockerImagesByProjectID(ctx, projectHumanID)
	if err != nil {
		return err
	}

	// If there are no images for this project, error out.
	if len(localImages) == 0 {
		return clierrors.Newf("No Docker images matching project '%s' found locally", projectHumanID).
			WithSuggestion("Build an image first with 'metaplay build image'")
	}

	// Use the first entry (they are reverse sorted by creation time).
	o.argImageNameTag = localImages[0].RepoTag
	o.imageFromList = true
	return nil
}

// resolveDeployImage returns the tag and metadata of the image to deploy: a local
// image when argImageNameTag includes a name ('mygame:TAG'), otherwise one already in repo.
func (o *deployGameServerOpts) resolveDeployImage(ctx context.Context, repo *envapi.EnvironmentImageRepository) (string, *envapi.MetaplayImageInfo, error) {
	nameTag := o.argImageNameTag
	if strings.Contains(nameTag, ":") {
		imageInfo, err := envapi.ReadLocalDockerImageMetadata(ctx, nameTag)
		if err != nil {
			return "", nil, o.explainImageError(err)
		}
		imageTag, err := extractDockerImageTag(nameTag)
		return imageTag, imageInfo, err
	}
	imageInfo, err := repo.FetchImageMetadata(repo.Reference(nameTag))
	return nameTag, imageInfo, err
}

// explainImageError returns err, from reading the local image to deploy, with a missing image
// explained when it came from the list of local images: the user did not type its name, and it was
// there when listed, which can be minutes ago when the user takes time to choose.
func (o *deployGameServerOpts) explainImageError(err error) error {
	if !o.imageFromList || !envapi.IsLocalImageNotFound(err) {
		return err
	}
	// Keep the Docker error as the cause, not the error whose message this one replaces.
	return clierrors.Wrapf(errors.Unwrap(err), "Local image '%s' was listed, but no longer exists: it was removed or re-tagged in the meantime", o.argImageNameTag).
		WithSuggestion("Run the command again to select from the images that exist now")
}

// selectDockerImageInteractively lets the user choose a local image of the
// project. With offerBuild, the list starts with an entry to build a new image,
// and choosing it returns buildNew instead of an image.
func selectDockerImageInteractively(ctx context.Context, title string, projectHumanID string, offerBuild bool) (image *envapi.MetaplayImageInfo, buildNew bool, err error) {
	// Resolve the local docker images matching project human ID.
	localImages, err := envapi.ReadLocalDockerImagesByProjectID(ctx, projectHumanID)
	if err != nil {
		return nil, false, err
	}

	// If there are no images for this project and none can be built, error out.
	if len(localImages) == 0 && !offerBuild {
		return nil, false, clierrors.Newf("No Docker images matching project '%s' found locally", projectHumanID).
			WithSuggestion("Build an image first with 'metaplay build image'")
	}

	// Precompute per-image columns and track max widths.
	type imageColumns struct {
		age, sdk, commit string
	}
	columns := make([]imageColumns, len(localImages))
	maxTagLen := len("TAG")
	maxAgeLen := len("AGE")
	maxSdkLen := len("SDK")
	maxCommitLen := len("COMMIT")
	for i := range localImages {
		img := &localImages[i]
		col := imageColumns{age: humanize.Time(img.CreatedTime)}
		if img.SdkVersion != "" {
			col.sdk = img.SdkVersion
		}
		if img.CommitID != "" {
			col.commit = img.CommitID
			if len(col.commit) > 12 {
				col.commit = col.commit[:12]
			}
		}
		columns[i] = col
		if len(img.RepoTag) > maxTagLen {
			maxTagLen = len(img.RepoTag)
		}
		if len(col.age) > maxAgeLen {
			maxAgeLen = len(col.age)
		}
		if len(col.sdk) > maxSdkLen {
			maxSdkLen = len(col.sdk)
		}
		if len(col.commit) > maxCommitLen {
			maxCommitLen = len(col.commit)
		}
	}

	// Build a header row aligned with the list items.
	// Note: the first gap is 1 space to match the single space between name and description in list items.
	const buildNewLabel = "Build new image"
	if offerBuild && len(buildNewLabel) > maxTagLen {
		maxTagLen = len(buildNewLabel)
	}
	header := fmt.Sprintf("%-*s %-*s  %-*s  %-*s", maxTagLen, "TAG", maxAgeLen, "AGE", maxSdkLen, "SDK", maxCommitLen, "COMMIT")

	// List items are indexes into localImages, with -1 for the build entry.
	choices := []int{}
	if offerBuild {
		choices = append(choices, -1)
	}
	for i := range localImages {
		choices = append(choices, i)
	}

	// Let the user choose from the list of images.
	chosen, err := tui.ChooseFromListDialogWithHeader(
		title,
		header,
		choices,
		func(choice *int) (string, string) {
			if *choice < 0 {
				return fmt.Sprintf("%-*s", maxTagLen, buildNewLabel), "from the project's current source"
			}
			col := columns[*choice]
			name := fmt.Sprintf("%-*s", maxTagLen, localImages[*choice].RepoTag)
			description := fmt.Sprintf("%-*s  %-*s  %-*s", maxAgeLen, col.age, maxSdkLen, col.sdk, maxCommitLen, col.commit)
			return name, description
		})
	if err != nil {
		return nil, false, err
	}

	if *chosen < 0 {
		log.Info().Msgf(" %s %s", styles.RenderSuccess("✓"), buildNewLabel)
		return nil, true, nil
	}
	selectedImage := &localImages[*chosen]
	log.Info().Msgf(" %s %s", styles.RenderSuccess("✓"), selectedImage.RepoTag)
	return selectedImage, false, nil
}

// mustUninstallExistingRelease tells whether an existing release of chart
// version existingVersion must be uninstalled before the chart of version
// newVersion is installed over it: crossing chart v0.8.0, in either direction,
// would leave the old and the new operator modifying the same resources. An
// existing version that does not parse is assumed to be the old operator. A
// local chart, of version 'local', has no version to compare, and is assumed
// recent, as for the schema validation.
func mustUninstallExistingRelease(existingVersion string, newVersion string) (bool, error) {
	threshold := semver.MustParse("0.8.0")

	newAboveV080 := true
	newChart := "the local chart"
	if newVersion != "local" {
		parsed, err := semver.NewVersion(newVersion)
		if err != nil {
			return false, fmt.Errorf("failed to parse Helm chart version '%s': %w", newVersion, err)
		}
		newAboveV080 = parsed.GreaterThanEqual(threshold)
		newChart = "v" + newVersion
	}

	existing, err := semver.NewVersion(existingVersion)
	if err != nil {
		log.Warn().Err(err).Msgf("Failed to parse existing Helm chart version '%s'. Assuming it might be the old operator, proceeding with deploy carefully.", existingVersion)
		return true, nil
	}
	if newAboveV080 != existing.GreaterThanEqual(threshold) {
		log.Info().Msgf("Going from Helm chart v%s to %s. Must uninstall existing release before installing new one.", existingVersion, newChart)
		return true, nil
	}
	return false, nil
}

// validateDeployBuildFlags refuses an image argument together with --build, which
// names its own image, invalid image build flags, and image build flags without --build.
func validateDeployBuildFlags(build bool, imageArg string, buildFlags serverImageBuildFlags, flags *pflag.FlagSet) error {
	if build {
		if imageArg != "" {
			return clierrors.NewUsageErrorf("Cannot specify an image '%s' together with --build", imageArg).
				WithSuggestion("Remove the image argument to deploy the image --build makes, or remove --build to deploy an existing image")
		}
		return buildFlags.validate()
	}
	for _, name := range serverImageBuildFlagNames() {
		if flags.Changed(name) {
			return clierrors.NewUsageErrorf("--%s requires --build", name).
				WithSuggestion("Add --build to build the image before deploying it")
		}
	}
	return nil
}

// validateLocalChartPath refuses a --local-chart-path that is not a local copy
// of chartName, the chart the command installs. An unset flag is accepted.
func validateLocalChartPath(localChartPath string, chartName string) error {
	if localChartPath == "" {
		return nil
	}
	if err := helmutil.ValidateLocalHelmChart(localChartPath, chartName); err != nil {
		return clierrors.WrapUsageError(err, "Invalid --local-chart-path").
			WithSuggestion(fmt.Sprintf("Pass the directory of a local copy of the %s chart, the one holding its Chart.yaml", chartName))
	}
	return nil
}

// Return the first non-empty string in the provided arguments.
func coalesceString(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// helmChartRepository is the Helm chart repository to deploy from: the
// --helm-chart-repo flag where given, then the project config's, then
// Metaplay's own.
func helmChartRepository(flagRepository string, configRepository string) string {
	return coalesceString(flagRepository, configRepository, "https://charts.metaplay.dev")
}

// helmValuesFiles is the Helm values files to deploy with: those given with
// --values, in their order, in place of the environment's from the project
// config.
func helmValuesFiles(flagValuesPaths []string, configValuesFiles []string) []string {
	if len(flagValuesPaths) > 0 {
		return flagValuesPaths
	}
	return configValuesFiles
}

// validateChartRepository refuses a --helm-chart-repo that the project config
// would refuse as its helmChartRepository. An unset flag is accepted.
func validateChartRepository(chartRepository string) error {
	if err := metaproj.ValidateHelmChartRepositoryURL(chartRepository); err != nil {
		return clierrors.WrapUsageError(err, fmt.Sprintf("Invalid --helm-chart-repo '%s'", chartRepository)).
			WithSuggestion("Pass the http or https URL of a Helm chart repository, e.g., 'https://charts.metaplay.dev'")
	}
	return nil
}

// validateValuesPaths refuses a --values that the project config would refuse
// as an environment's values file. An unset flag is accepted.
func validateValuesPaths(valuesPaths []string) error {
	for _, valuesPath := range valuesPaths {
		if err := metaproj.ValidateHelmValuesFile(valuesPath); err != nil {
			return clierrors.WrapUsageError(err, fmt.Sprintf("Invalid --values '%s'", valuesPath)).
				WithSuggestion("Pass the path to a .yaml or .yml Helm values file, relative to the current directory")
		}
	}
	return nil
}
