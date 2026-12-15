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

// Choices are exact identifiers for scripts. Labels name the same choices
// for people. NextStep replaces the default hint.
type environmentSelectionError struct {
	Code, Message string
	Choices       []string
	Labels        []string
	NextStep      string
}

func (e *environmentSelectionError) Error() string { return e.Message }

// A liveTarget is a project or one of its environments as the portal reports
// it now. ProjectName is known only when selection read the project list.
type liveTarget struct {
	Project     *portalapi.GetProjectEnvironmentStatusResponse
	Environment *portalapi.GetEnvironmentResponse
	ProjectName string
}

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
		// A local file problem must not read as a failed portal request.
		return nil, &environmentSelectionError{
			Code: "project_file_unreadable", Message: "Could not read " + metaproj.ConfigFileName + ".",
			NextStep: "Check the file's permissions, or select the project with --project-id.",
		}
	}
	var checkout environmentCheckout
	if yaml.Unmarshal(data, &checkout) != nil || checkout.ProjectID == "" {
		return nil, clierrors.NewUsageError("Check projectID and environments in metaplay-project.yaml")
	}
	return &checkout, nil
}

func resolveLiveTarget(ctx context.Context, client *portalapi.Client, projectUUID, projectID, target string) (*liveTarget, error) {
	return resolveEnvironmentTarget(ctx, client, projectUUID, projectID, target, false)
}

// Destructive commands cannot resolve ambiguity through a picker or prefer
// one spelling over another when multiple live environments match.
func resolveEnvironmentTarget(ctx context.Context, client *portalapi.Client, projectUUID, projectID, target string, strict bool) (*liveTarget, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if projectUUID != "" && !portalapi.IsValidUUID(projectUUID) {
		return nil, clierrors.NewUsageError("Invalid --project-uuid")
	}
	if projectID != "" && metaproj.ValidateProjectID(projectID) != nil {
		return nil, clierrors.NewUsageError("Invalid --project-id")
	}
	projectUUID = strings.ToLower(projectUUID)
	direct := portalapi.IsValidUUID(target)
	var checkout *environmentCheckout
	if flagProjectConfigPath != "" || (!direct && projectUUID == "" && projectID == "") {
		var err error
		checkout, err = readEnvironmentCheckout()
		if err != nil {
			return nil, err
		}
		if checkout != nil {
			if projectID != "" && checkout.ProjectID != projectID {
				return nil, clierrors.NewUsageError("--project and --project-id select different projects")
			}
			projectID = checkout.ProjectID
		}
	} else if !direct && target != "" {
		// An explicit project takes precedence over the current directory.
		// A readable checkout can still supply aliases if the live project ID matches.
		var err error
		checkout, err = readEnvironmentCheckout()
		if strict && err != nil {
			return nil, &environmentSelectionError{
				Code: "project_file_unreadable", Message: "Could not verify local environment aliases.",
				NextStep: "Repair metaplay-project.yaml or specify the exact environment UUID.",
			}
		}
	}
	if direct {
		env, err := inspectEnvironmentUUID(client, projectUUID, projectID, target)
		if err != nil {
			return nil, err
		}
		return &liveTarget{Environment: env}, nil
	}

	if projectUUID == "" && projectID == "" {
		// Environment IDs are lowercase. Only something shaped like one can be
		// found without a project.
		id := strings.ToLower(target)
		lookedUp := metaproj.ValidateEnvironmentID(portalapi.HostingTypeSelfHosted, id) == nil
		if lookedUp {
			matches, err := client.FetchEnvironmentsByHumanID(id, "")
			if err != nil {
				return nil, err
			}
			if len(matches) > 0 {
				env, err := inspectLiveMatch(client, matches, strict)
				if err != nil {
					return nil, err
				}
				return &liveTarget{Environment: env}, nil
			}
		}
		if strict || !tui.IsInteractiveMode() {
			if target == "" {
				return nil, clierrors.NewUsageError("Specify a project with --project-id, --project-uuid or --project")
			}
			if !lookedUp {
				return nil, clierrors.NewUsageError("Specify a project with --project-id to look up an environment by display name")
			}
			return nil, &environmentSelectionError{
				Code: "environment_not_found", Message: fmt.Sprintf("No environment has the ID %q.", target),
				NextStep: "To look up a display name or a short ID, add --project-id. A full environment ID or UUID works without a project.",
			}
		}
	}
	projectName := ""
	if projectUUID == "" {
		selected, err := chooseOrgAndProject(client, projectID)
		if err != nil {
			if errors.Is(err, tui.ErrSelectionCanceled) {
				return nil, &environmentSelectionError{Code: "selection_canceled", Message: "Project selection canceled.", NextStep: "Specify the project with --project-id to skip the list."}
			}
			return nil, err
		}
		if selected.UUID == "" {
			return nil, &environmentSelectionError{Code: "missing_project_uuid", Message: "The portal did not return a project UUID. Specify --project-uuid."}
		}
		projectUUID, projectID, projectName = selected.UUID, selected.HumanID, selected.Name
	}
	project, err := client.GetProjectEnvironmentStatus(projectUUID)
	if err != nil {
		return nil, err
	}
	if projectID != "" && projectID != project.ProjectId {
		return nil, &environmentSelectionError{
			Code: "project_mismatch", Message: "The project selectors refer to different projects.",
			NextStep: "Compare the IDs with 'metaplay get projects --format=json' and specify one project.",
		}
	}
	if target == "" {
		return &liveTarget{Project: project, ProjectName: projectName}, nil
	}
	matches, err := liveEnvironmentMatches(project, projectName, checkout, target, strict)
	if err != nil {
		return nil, err
	}
	env, err := inspectLiveMatch(client, matches, strict)
	if err != nil {
		return nil, err
	}
	if strict && env.ProjectId != nil && *env.ProjectId != project.ProjectId {
		return nil, &environmentSelectionError{Code: "project_mismatch", Message: "The environment project changed during selection."}
	}
	return &liveTarget{Environment: env, ProjectName: projectName}, nil
}

func inspectEnvironmentUUID(client *portalapi.Client, projectUUID, projectID, target string) (*portalapi.GetEnvironmentResponse, error) {
	env, err := client.GetEnvironment(strings.ToLower(target))
	if err != nil {
		return nil, err
	}
	// A UUID mismatch is settled without asking the portal for the project ID.
	mismatch := projectUUID != "" && projectUUID != env.ProjectUuid.String()
	if !mismatch && projectID != "" {
		id := env.ProjectId
		if id == nil {
			project, err := client.GetProjectEnvironmentStatus(env.ProjectUuid.String())
			if err != nil {
				return nil, err
			}
			id = &project.ProjectId
		}
		mismatch = *id != projectID
	}
	if mismatch {
		return nil, &environmentSelectionError{
			Code: "project_mismatch", Message: "The environment does not belong to the specified project.",
			NextStep: "List the project's environments with 'metaplay get env' and the same project flag.",
		}
	}
	return env, nil
}

// DNS names are case insensitive and may end with the root label.
func sameStackDomain(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

func liveEnvironmentMatches(project *portalapi.GetProjectEnvironmentStatusResponse, projectName string, checkout *environmentCheckout, target string, strict bool) ([]portalapi.EnvironmentInfo, error) {
	// Never let a stale alias silently fall through to a different live name.
	var aliases []metaproj.ProjectEnvironmentConfig
	if checkout != nil && checkout.ProjectID == project.ProjectId {
		for _, local := range checkout.Environments {
			if slices.ContainsFunc(local.Aliases, func(alias string) bool {
				return alias == target || (strict && strings.EqualFold(alias, target))
			}) {
				aliases = append(aliases, local)
			}
		}
	}
	// An exact ID, name or alias wins. Otherwise ignore letter case, so a
	// name typed from memory still finds its environment.
	var exact, folded, conflicts []portalapi.EnvironmentInfo
	var choices, labels []string
	verified := make([]bool, len(aliases))
	short := project.ProjectId + "-" + target
	for _, env := range project.Environments {
		choices = append(choices, env.EnvironmentUuid.String())
		labels = append(labels, nameWithID(env.Name, env.EnvironmentId))
		match := env.EnvironmentId == target || env.Name == target || env.EnvironmentId == short
		aliasConflict := false
		for i, alias := range aliases {
			if alias.HumanID == env.EnvironmentId && alias.StackDomain != "" && sameStackDomain(alias.StackDomain, env.StackDomain) {
				verified[i] = true
				if slices.Contains(alias.Aliases, target) {
					match = true
				} else {
					aliasConflict = true
				}
			}
		}
		info := portalapi.EnvironmentInfo{
			UID:         env.EnvironmentUuid.String(),
			ProjectUID:  project.ProjectUuid.String(),
			HumanID:     env.EnvironmentId,
			StackDomain: env.StackDomain,
			Name:        env.Name,
		}
		if match {
			exact = append(exact, info)
		} else if strings.EqualFold(env.EnvironmentId, target) || strings.EqualFold(env.Name, target) || strings.EqualFold(env.EnvironmentId, short) {
			folded = append(folded, info)
		} else if aliasConflict {
			// A case-only alias match can veto a different target, never select one.
			conflicts = append(conflicts, info)
		}
	}
	if slices.Contains(verified, false) {
		return nil, &environmentSelectionError{
			Code: "stale_alias", Message: fmt.Sprintf("The alias %q in metaplay-project.yaml no longer matches an environment on its configured stack.", target),
			Choices: choices, Labels: labels, NextStep: "Use one of the IDs above, then refresh the file with 'metaplay update project-environments'.",
		}
	}
	matches := exact
	if strict || len(matches) == 0 {
		matches = append(matches, folded...)
	}
	if len(matches) == 0 {
		next := "Use one of the IDs above, or list them with 'metaplay get env --project-id " + project.ProjectId + "'."
		if len(labels) == 0 {
			next = "The project has no environments you can see."
		}
		return nil, &environmentSelectionError{
			Code: "environment_not_found", Message: fmt.Sprintf("No environment in %s matches %q.", nameWithID(projectName, project.ProjectId), target),
			Choices: choices, Labels: labels, NextStep: next,
		}
	}
	return append(matches, conflicts...), nil
}

func inspectLiveMatch(client *portalapi.Client, matches []portalapi.EnvironmentInfo, strict bool) (*portalapi.GetEnvironmentResponse, error) {
	selected := &matches[0]
	if len(matches) > 1 {
		if strict || !tui.IsInteractiveMode() {
			var choices, labels []string
			for _, env := range matches {
				choices = append(choices, env.UID)
				labels = append(labels, fmt.Sprintf("%s on %s: %s", nameWithID(env.Name, env.HumanID), env.StackDomain, env.UID))
			}
			return nil, &environmentSelectionError{
				Code: "ambiguous_environment", Message: "Several environments match this target.",
				Choices: choices, Labels: labels, NextStep: "Specify one of the environment UUIDs above.",
			}
		}
		var err error
		selected, err = tui.ChooseFromListDialog("Select Target Environment", matches, func(env *portalapi.EnvironmentInfo) (string, string) {
			return env.Name, fmt.Sprintf("%s on %s (%s)", env.HumanID, env.StackDomain, env.UID)
		})
		if errors.Is(err, tui.ErrSelectionCanceled) {
			return nil, &environmentSelectionError{Code: "selection_canceled", Message: "Environment selection canceled.", NextStep: "Specify one of the environment UUIDs to skip the list."}
		}
		if err != nil {
			return nil, err
		}
	}
	env, err := client.GetEnvironment(selected.UID)
	if err != nil {
		return nil, err
	}
	if (strict && env.Name != selected.Name) || env.ProjectUuid.String() != selected.ProjectUID || env.EnvironmentId != selected.HumanID || !sameStackDomain(env.StackDomain, selected.StackDomain) {
		return nil, &environmentSelectionError{Code: "environment_changed", Message: "The environment changed during selection.", NextStep: "List the project's environments again and retry."}
	}
	return env, nil
}
