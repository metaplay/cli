/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
)

type environmentSelectionError struct {
	Code, Message string
	Choices       []string
}

func (e *environmentSelectionError) Error() string { return e.Message }

// Read only targeting fields. A listing needs neither a working build setup
// nor a complete, up-to-date local environment list.
type environmentCheckout struct {
	ProjectID    string                              `yaml:"projectID"`
	Environments []metaproj.ProjectEnvironmentConfig `yaml:"environments"`
}

func readEnvironmentCheckout() (*environmentCheckout, error) {
	dir, err := findProjectDirectory()
	if errors.Is(err, errProjectNotFound) {
		return nil, nil
	}
	if err != nil {
		if flagProjectConfigPath != "" {
			return nil, clierrors.NewUsageError("Specify a project directory containing metaplay-project.yaml")
		}
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, metaproj.ConfigFileName))
	if err != nil {
		return nil, err
	}
	var checkout environmentCheckout
	if yaml.Unmarshal(data, &checkout) != nil || checkout.ProjectID == "" {
		return nil, clierrors.NewUsageError("Check projectID and environments in metaplay-project.yaml")
	}
	return &checkout, nil
}

func resolveLiveEnvironment(ctx context.Context, client *portalapi.Client, projectUUID, projectID, target string) (*portalapi.GetProjectEnvironmentStatusResponse, *portalapi.GetEnvironmentResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if projectUUID != "" && !portalapi.IsValidUUID(projectUUID) {
		return nil, nil, clierrors.NewUsageError("Invalid --project-uuid")
	}
	if projectID != "" && metaproj.ValidateProjectID(projectID) != nil {
		return nil, nil, clierrors.NewUsageError("Invalid --project-id")
	}
	projectUUID = strings.ToLower(projectUUID)
	direct := portalapi.IsValidUUID(target)
	var checkout *environmentCheckout
	if flagProjectConfigPath != "" || (!direct && projectUUID == "" && projectID == "") {
		var err error
		checkout, err = readEnvironmentCheckout()
		if err != nil {
			return nil, nil, err
		}
		if checkout != nil {
			if projectID != "" && checkout.ProjectID != projectID {
				return nil, nil, clierrors.NewUsageError("--project and --project-id select different projects")
			}
			projectID = checkout.ProjectID
		}
	} else if !direct && target != "" {
		// An explicit project takes precedence over the current directory.
		// A readable checkout can still supply aliases if the live project ID matches.
		checkout, _ = readEnvironmentCheckout()
	}
	if direct {
		env, err := inspectEnvironmentUUID(client, projectUUID, projectID, target)
		return nil, env, err
	}

	if projectUUID == "" && projectID == "" {
		if metaproj.ValidateEnvironmentID(portalapi.HostingTypeSelfHosted, target) == nil {
			matches, err := client.FetchEnvironmentsByHumanID(target, "")
			if err != nil {
				return nil, nil, err
			}
			if len(matches) > 0 {
				env, err := inspectLiveMatch(client, matches)
				return nil, env, err
			}
			if !tui.IsInteractiveMode() {
				return nil, nil, &environmentSelectionError{Code: "environment_not_found", Message: "No environment matches this ID. For names or aliases, specify a project."}
			}
		}
		if !tui.IsInteractiveMode() {
			return nil, nil, clierrors.NewUsageError("Specify --project-uuid or --project-id, or use a full environment UUID or human ID")
		}
	}
	if projectUUID == "" {
		selected, err := chooseOrgAndProject(client, projectID)
		if err != nil {
			return nil, nil, err
		}
		if selected.UUID == "" {
			return nil, nil, &environmentSelectionError{Code: "missing_project_uuid", Message: "Portal did not return a project UUID. Specify --project-uuid."}
		}
		projectUUID, projectID = selected.UUID, selected.HumanID
	}
	project, err := client.GetProjectEnvironmentStatus(projectUUID)
	if err != nil {
		return nil, nil, err
	}
	if projectID != "" && projectID != project.ProjectId {
		return nil, nil, clierrors.NewUsageError("Project selectors refer to different projects")
	}
	if target == "" {
		return project, nil, nil
	}
	matches, err := liveEnvironmentMatches(project, checkout, target)
	if err != nil {
		return nil, nil, err
	}
	env, err := inspectLiveMatch(client, matches)
	return nil, env, err
}

func inspectEnvironmentUUID(client *portalapi.Client, projectUUID, projectID, target string) (*portalapi.GetEnvironmentResponse, error) {
	env, err := client.GetEnvironment(strings.ToLower(target))
	if err != nil {
		return nil, err
	}
	if projectUUID != "" && projectUUID != env.ProjectUuid.String() {
		return nil, clierrors.NewUsageError("Environment does not belong to the specified project")
	}
	if projectID != "" {
		id := env.ProjectId
		if id == nil {
			project, err := client.GetProjectEnvironmentStatus(env.ProjectUuid.String())
			if err != nil {
				return nil, err
			}
			id = &project.ProjectId
		}
		if *id != projectID {
			return nil, clierrors.NewUsageError("Environment does not belong to the specified project")
		}
	}
	return env, nil
}

// DNS names are case insensitive and may end with the root label.
func sameStackDomain(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

func liveEnvironmentMatches(project *portalapi.GetProjectEnvironmentStatusResponse, checkout *environmentCheckout, target string) ([]portalapi.EnvironmentInfo, error) {
	// Never let a stale alias silently fall through to a different live name.
	var aliases []metaproj.ProjectEnvironmentConfig
	if checkout != nil && checkout.ProjectID == project.ProjectId {
		for _, local := range checkout.Environments {
			if slices.Contains(local.Aliases, target) {
				aliases = append(aliases, local)
			}
		}
	}
	var matches []portalapi.EnvironmentInfo
	var choices []string
	verified := make([]bool, len(aliases))
	for _, env := range project.Environments {
		choices = append(choices, env.EnvironmentUuid.String())
		match := env.EnvironmentId == target || env.Name == target || env.EnvironmentId == project.ProjectId+"-"+target
		for i, alias := range aliases {
			if alias.HumanID == env.EnvironmentId && alias.StackDomain != "" && sameStackDomain(alias.StackDomain, env.StackDomain) {
				verified[i] = true
				match = true
			}
		}
		if match {
			matches = append(matches, portalapi.EnvironmentInfo{
				UID:         env.EnvironmentUuid.String(),
				ProjectUID:  project.ProjectUuid.String(),
				HumanID:     env.EnvironmentId,
				StackDomain: env.StackDomain,
				Name:        env.Name,
			})
		}
	}
	if slices.Contains(verified, false) {
		return nil, &environmentSelectionError{Code: "stale_alias", Message: "The local alias no longer matches an environment on its configured stack. Use a live environment UUID.", Choices: choices}
	}
	if len(matches) == 0 {
		return nil, &environmentSelectionError{Code: "environment_not_found", Message: "No environment matches this target. Check the project and environment UUID.", Choices: choices}
	}
	return matches, nil
}

func inspectLiveMatch(client *portalapi.Client, matches []portalapi.EnvironmentInfo) (*portalapi.GetEnvironmentResponse, error) {
	selected := &matches[0]
	if len(matches) > 1 {
		if !tui.IsInteractiveMode() {
			var choices []string
			for _, env := range matches {
				choices = append(choices, env.UID)
			}
			return nil, &environmentSelectionError{Code: "ambiguous_environment", Message: "Multiple environments match. Specify an environment UUID.", Choices: choices}
		}
		var err error
		selected, err = tui.ChooseFromListDialog("Select Target Environment", matches, func(env *portalapi.EnvironmentInfo) (string, string) {
			return env.Name, fmt.Sprintf("%s on %s (%s)", env.HumanID, env.StackDomain, env.UID)
		})
		if err != nil {
			return nil, err
		}
	}
	env, err := client.GetEnvironment(selected.UID)
	if err != nil {
		return nil, err
	}
	if env.ProjectUuid.String() != selected.ProjectUID || env.EnvironmentId != selected.HumanID || !sameStackDomain(env.StackDomain, selected.StackDomain) {
		return nil, &environmentSelectionError{Code: "environment_changed", Message: "The environment changed during selection. List the project again."}
	}
	return env, nil
}
