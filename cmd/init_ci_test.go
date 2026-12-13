/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/metaplay/cli/pkg/metaproj"
)

func TestInitCIRejectsSharedHumanIDEvenWhenSelectedByAlias(t *testing.T) {
	project := &metaproj.MetaplayProject{Config: metaproj.ProjectConfig{
		ProjectHumanID: "blue-game",
		Environments: []metaproj.ProjectEnvironmentConfig{
			{HumanID: "blue-game-dev", StackDomain: "one.example.com", Aliases: []string{"first"}},
			{HumanID: "blue-game-dev", StackDomain: "two.example.com"},
		},
	}}
	env, err := project.Config.FindEnvironmentConfig("first")
	if err != nil {
		t.Fatal(err)
	}
	opts := initCIOpts{project: project, projectDir: t.TempDir(), ciProvider: CIProviderGeneric, environments: []metaproj.ProjectEnvironmentConfig{*env}}
	if err := opts.Run(&cobra.Command{}); err == nil || !strings.Contains(err.Error(), `Cannot generate CI command for "blue-game-dev"`) {
		t.Fatalf("expected shared human ID error, got %v", err)
	}
}
