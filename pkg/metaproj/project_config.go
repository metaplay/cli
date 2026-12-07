/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package metaproj

import (
	"github.com/hashicorp/go-version"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/sitedeploy"
)

// Name of the Metaplay project config file.
const ConfigFileName = "metaplay-project.yaml"

// Configuration for dashboard ($.features.dashboard in metaplay-project.yaml).
type DashboardFeatureConfig struct {
	UseCustom bool   `yaml:"useCustom"`
	RootDir   string `yaml:"rootDir"`
}

// Configuration for features ($.features in metaplay-project.yaml).
type ProjectFeaturesConfig struct {
	Dashboard DashboardFeatureConfig `yaml:"dashboard"`
}

// IntegrationTestsConfig configures integration test behavior ($.integrationTests in metaplay-project.yaml).
type IntegrationTestsConfig struct {
	Docker    *IntegrationTestDockerConfig    `yaml:"docker,omitempty"`
	Server    *IntegrationTestContainerConfig `yaml:"server,omitempty"`
	BotClient *IntegrationTestContainerConfig `yaml:"botClient,omitempty"`
}

// IntegrationTestDockerConfig configures docker build options for integration tests.
type IntegrationTestDockerConfig struct {
	BuildArgs []string `yaml:"buildArgs,omitempty"`
}

// IntegrationTestContainerConfig configures container runtime options for integration tests.
type IntegrationTestContainerConfig struct {
	Args []string          `yaml:"args,omitempty"`
	Env  map[string]string `yaml:"env,omitempty"`
}

// WebClientConfig is a web client that 'metaplay deploy webclient' uploads to an
// environment's CDN ($.webClients[] in metaplay-project.yaml).
type WebClientConfig struct {
	Name      string `yaml:"name"`
	SourceDir string `yaml:"sourceDir"` // Relative path to the built site, eg, its 'dotnet publish' wwwroot

	sitedeploy.Config `yaml:",inline"`
}

// GameConfigConfig configures where the game config sources and the built archives are, for the
// 'metaplay gameconfig' commands ($.gameConfig in metaplay-project.yaml). All paths are relative
// to metaplay-project.yaml.
type GameConfigConfig struct {
	SourceDir      string   `yaml:"sourceDir"`                // Directory of the game config source files
	StaticArchive  string   `yaml:"staticArchive,omitempty"`  // The full (server) archive; see GetGameConfigStaticArchive() for the default
	SharedArchives []string `yaml:"sharedArchives,omitempty"` // The shared (client) archive copies; see GetGameConfigSharedArchives() for the default
}

// Metaplay project config file, named `metaplay-project.yaml`.
// Note: When adding new fields, remember to update ValidateProjectConfig().
type ProjectConfig struct {
	// Warnings found while loading the file. Callers print them on stderr, so they stay out of
	// command output such as JSON.
	LoadWarnings []string `yaml:"-" json:"-"`

	ProjectHumanID string `yaml:"projectID"`     // The project's human ID (as in the portal)
	BuildRootDir   string `yaml:"buildRootDir"`  // Relative path to the docker build root directory
	SdkRootDir     string `yaml:"sdkRootDir"`    // Relative path to the MetaplaySDK directory
	BackendDir     string `yaml:"backendDir"`    // Relative path to the project-specific backend directory
	SharedCodeDir  string `yaml:"sharedCodeDir"` // Relative path to the shared code directory

	// Relative path to the Unity (client) project (optional).
	//
	// Deprecated: Only needed during 'metaplay init project'. Do not add new uses; will be removed in the future.
	UnityProjectDir string `yaml:"unityProjectDir"`

	DotnetRuntimeVersion *version.Version `yaml:"dotnetRuntimeVersion"` // .NET runtime version that the project is using (major.minor); depends on the SDK version, eg, '10.0' (older SDKs use '8.0' or '9.0')

	HelmChartRepository   string `yaml:"helmChartRepository"`   // Helm chart repository to use (defaults to 'https://charts.metaplay.dev')
	ServerChartVersion    string `yaml:"serverChartVersion"`    // Version of the game server Helm chart to use (or 'latest-prerelease' for absolute latest)
	BotClientChartVersion string `yaml:"botClientChartVersion"` // Version of the bot client Helm chart to use (or 'latest-prerelease' for absolute latest)

	AuthProviders map[string]*auth.AuthProviderConfig `yaml:"authProviders,omitempty"`

	Features ProjectFeaturesConfig `yaml:"features"`

	IntegrationTests *IntegrationTestsConfig `yaml:"integrationTests,omitempty"`

	WebClients []WebClientConfig `yaml:"webClients,omitempty"`

	GameConfig *GameConfigConfig `yaml:"gameConfig,omitempty"`

	Environments []ProjectEnvironmentConfig `yaml:"environments"`
}
