/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	clierrors "github.com/metaplay/cli/internal/errors"
)

// --helm-chart-repo overrides the project config's repository, which
// overrides Metaplay's own.
func TestHelmChartRepository_FlagOverridesTheProjectConfig(t *testing.T) {
	for _, tc := range []struct {
		name             string
		flagRepository   string
		configRepository string
		want             string
	}{
		{"flag and config", "https://flag.example", "https://config.example", "https://flag.example"},
		{"config only", "", "https://config.example", "https://config.example"},
		{"flag only", "https://flag.example", "", "https://flag.example"},
		{"neither", "", "", "https://charts.metaplay.dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := helmChartRepository(tc.flagRepository, tc.configRepository); got != tc.want {
				t.Errorf("helmChartRepository(%q, %q) = %q, want %q", tc.flagRepository, tc.configRepository, got, tc.want)
			}
		})
	}
}

// --values replaces the environment's values file from the project config,
// rather than adding to it, and keeps every file it is given, in order.
func TestHelmValuesFiles_FlagReplacesTheProjectConfigs(t *testing.T) {
	configValuesFiles := []string{"Backend/Deployments/develop-server.yaml"}

	for _, tc := range []struct {
		name            string
		flagValuesPaths []string
		want            []string
	}{
		{"with --values", []string{"custom.yaml"}, []string{"custom.yaml"}},
		{"with --values twice", []string{"base.yaml", "custom.yaml"}, []string{"base.yaml", "custom.yaml"}},
		{"without --values", nil, configValuesFiles},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := helmValuesFiles(tc.flagValuesPaths, configValuesFiles); !slices.Equal(got, tc.want) {
				t.Errorf("helmValuesFiles(%q, %v) = %v, want %v", tc.flagValuesPaths, configValuesFiles, got, tc.want)
			}
		})
	}
}

// Each deploy command refuses, in Prepare, a --helm-chart-repo or --values that
// the project config would refuse in their place, before Run resolves the
// environment, which may ask to log in first. The refusal is a usage error
// that names the flag.
func TestDeploy_PrepareRefusesWhatTheProjectConfigWould(t *testing.T) {
	dir := t.TempDir()
	writeFile := func(name string, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	valuesFile := writeFile("values.yaml", "replicas: 1\n")
	valuesDir := filepath.Join(dir, "values.d.yaml")
	if err := os.Mkdir(valuesDir, 0o700); err != nil {
		t.Fatal(err)
	}

	otherValuesFile := writeFile("other.yaml", "replicas: 2\n")
	missingValuesFile := filepath.Join(dir, "missing.yaml")

	cases := []struct {
		name            string
		chartRepository string
		valuesPaths     []string
		refusedFlag     string // empty where Prepare accepts
	}{
		{name: "no overrides"},
		{name: "chart repository", chartRepository: "https://charts.example.com"},
		{name: "values file", valuesPaths: []string{valuesFile}},
		{name: "two values files", valuesPaths: []string{valuesFile, otherValuesFile}},
		{name: "chart repository with no scheme", chartRepository: "charts.example.com", refusedFlag: "--helm-chart-repo"},
		{name: "chart repository with another scheme", chartRepository: "oci://charts.example.com", refusedFlag: "--helm-chart-repo"},
		{name: "values file that is not there", valuesPaths: []string{missingValuesFile}, refusedFlag: "--values"},
		{name: "second values file that is not there", valuesPaths: []string{valuesFile, missingValuesFile}, refusedFlag: "--values '" + missingValuesFile + "'"},
		{name: "values directory", valuesPaths: []string{valuesDir}, refusedFlag: "--values"},
		{name: "values file not named as YAML", valuesPaths: []string{writeFile("values.txt", "replicas: 1\n")}, refusedFlag: "--values"},
		{name: "values file that is not YAML", valuesPaths: []string{writeFile("broken.yaml", "replicas: [1\n")}, refusedFlag: "--values"},
	}

	commands := []struct {
		name    string
		prepare func(chartRepository string, valuesPaths []string) error
	}{
		{
			name: "deploy server",
			prepare: func(chartRepository string, valuesPaths []string) error {
				o := deployGameServerOpts{flagHelmChartRepository: chartRepository, flagHelmValuesPaths: valuesPaths}
				return o.Prepare(&cobra.Command{}, nil)
			},
		},
		{
			name: "deploy botclient",
			prepare: func(chartRepository string, valuesPaths []string) error {
				o := deployBotClientOpts{argImageTag: "20260601-153000-1a27c25", flagHelmChartRepository: chartRepository, flagHelmValuesPaths: valuesPaths}
				return o.Prepare(nil, nil)
			},
		},
	}
	for _, command := range commands {
		for _, tc := range cases {
			t.Run(command.name+"/"+tc.name, func(t *testing.T) {
				err := command.prepare(tc.chartRepository, tc.valuesPaths)
				if tc.refusedFlag == "" {
					if err != nil {
						t.Errorf("refused: %v", err)
					}
					return
				}
				if err == nil {
					t.Fatal("accepted")
				}
				if !clierrors.IsUsageError(err) {
					t.Errorf("error = %v, want a usage error", err)
				}
				if !strings.Contains(err.Error(), tc.refusedFlag) {
					t.Errorf("error %q does not name %s", err, tc.refusedFlag)
				}
			})
		}
	}
}

// -f/--values can be repeated, as Helm's own can, and each command keeps every
// file it is given, in order, rather than only the last.
func TestDeploy_ValuesFlagIsRepeatable(t *testing.T) {
	for _, name := range []string{"server", "botclient"} {
		t.Run("deploy "+name, func(t *testing.T) {
			cmd, _, err := rootCmd.Find([]string{"deploy", name})
			if err != nil {
				t.Fatal(err)
			}
			values := cmd.Flags().Lookup("values")
			t.Cleanup(func() {
				if slice, ok := values.Value.(pflag.SliceValue); ok {
					_ = slice.Replace(nil)
				}
			})

			if err := cmd.ParseFlags([]string{"-f", "base.yaml", "--values", "custom.yaml"}); err != nil {
				t.Fatal(err)
			}
			got, err := cmd.Flags().GetStringArray("values")
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{"base.yaml", "custom.yaml"}; !slices.Equal(got, want) {
				t.Errorf("--values = %v, want %v", got, want)
			}
		})
	}
}

// --build names its own image, so an image argument is refused with it. The
// image build flags are validated with it, and refused without it.
func TestValidateDeployBuildFlags(t *testing.T) {
	for _, tc := range []struct {
		name     string
		build    bool
		imageArg string
		args     []string
		wantErr  bool
	}{
		{"neither", false, "", nil, false},
		{"image without --build", false, "mygame:20260601-153000-1a27c25", nil, false},
		{"--build alone", true, "", nil, false},
		{"--build with build flags", true, "", []string{"--architecture=arm64", "--commit-id=abc", "--build-number=7", "--engine=buildx"}, false},
		{"--build with an image", true, "mygame:20260601-153000-1a27c25", nil, true},
		{"--build with latest-local", true, "latest-local", nil, true},
		{"--architecture without --build", false, "", []string{"--architecture=arm64"}, true},
		{"--commit-id without --build", false, "", []string{"--commit-id=abc"}, true},
		{"--build-number without --build", false, "", []string{"--build-number=7"}, true},
		{"--engine without --build", false, "", []string{"--engine=buildx"}, true},
		{"--build with an unknown architecture", true, "", []string{"--architecture=x86"}, true},
		{"--build with an unknown engine", true, "", []string{"--engine=podman"}, true},
		{"--build with buildkit and two architectures", true, "", []string{"--engine=buildkit", "--architecture=amd64,arm64"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
			buildFlags := serverImageBuildFlags{}
			addServerImageBuildFlags(flags, &buildFlags)
			if err := flags.Parse(tc.args); err != nil {
				t.Fatalf("parse flags: %v", err)
			}
			err := validateDeployBuildFlags(tc.build, tc.imageArg, buildFlags, flags)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if !clierrors.IsUsageError(err) {
				t.Fatalf("want a usage error, got %v", err)
			}
		})
	}
}

// Extra Helm arguments are parsed in Prepare, so a mistake such as a docker
// build argument fails before the environment is resolved or an image is built.
func TestDeployServer_PrepareParsesHelmExtraArgs(t *testing.T) {
	o := deployGameServerOpts{flagBuild: true, extraArgs: []string{"--build-arg", "FOO=bar"}}
	if err := o.Prepare(&cobra.Command{}, nil); !clierrors.IsUsageError(err) {
		t.Fatalf("want a usage error for an unknown Helm flag, got %v", err)
	}

	o = deployGameServerOpts{extraArgs: []string{"--set", "replicas=2"}}
	if err := o.Prepare(&cobra.Command{}, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if o.helmSetValues["replicas"] != int64(2) {
		t.Errorf("helmSetValues = %v, want replicas=2", o.helmSetValues)
	}
}
