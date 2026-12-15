/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"fmt"
	"net/url"
	"strings"

	"sigs.k8s.io/json"
)

// Older Portals omit discovery UUIDs. Track presence separately because the
// generated UUID fields decode both omission and a valid all-zero UUID alike.
type projectList struct {
	ListProjectsResponse
	fields struct {
		Organizations []struct {
			HasUUID  discoveryUUIDPresent `json:"organizationUuid"`
			Projects []struct {
				HasUUID discoveryUUIDPresent `json:"projectUuid"`
			} `json:"projects"`
		} `json:"organizations"`
	}
}

type discoveryUUIDPresent bool

// UnmarshalJSON validates the wire format before the generated model normalizes it.
func (present *discoveryUUIDPresent) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.UnmarshalCaseSensitivePreserveInts(data, &value); err != nil || !cliUUIDPattern.MatchString(value) {
		return fmt.Errorf("invalid discovery UUID")
	}
	*present = true
	return nil
}

// UnmarshalJSON records which UUIDs the Portal supplied alongside the typed response.
func (list *projectList) UnmarshalJSON(data []byte) error {
	if err := json.UnmarshalCaseSensitivePreserveInts(data, &list.fields); err != nil {
		return err
	}
	duplicates, err := json.UnmarshalStrict(data, &list.ListProjectsResponse, json.DisallowDuplicateFields)
	if err != nil {
		return err
	}
	if len(duplicates) != 0 {
		return fmt.Errorf("duplicate field in project list")
	}
	return nil
}

// FetchUserOrgsAndProjects lists visible projects grouped by organization.
func (c *Client) FetchUserOrgsAndProjects() ([]OrganizationWithProjects, error) {
	result, err := cliGet[projectList](c, "/api/cli/v1/projects")
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	if result.Organizations == nil {
		return nil, fmt.Errorf("missing organizations in Portal response")
	}
	orgs := make([]OrganizationWithProjects, len(result.Organizations))
	seen := make(map[string]bool)
	for i, org := range result.Organizations {
		if org.Name == "" || org.Role == "" || org.Projects == nil {
			return nil, fmt.Errorf("missing required field in organizations[%d]", i)
		}
		fields := result.fields.Organizations[i]
		projects := make([]ProjectInfo, len(org.Projects))
		for j, p := range org.Projects {
			if p.ProjectId == "" || p.Name == "" || p.Tier == "" {
				return nil, fmt.Errorf("missing required field in organizations[%d].projects[%d]", i, j)
			}
			if seen[p.ProjectId] {
				return nil, fmt.Errorf("multiple projects match %q", p.ProjectId)
			}
			seen[p.ProjectId] = true
			projects[j] = ProjectInfo{HumanID: p.ProjectId, Name: p.Name, Type: ProjectTier(p.Tier)}
			if fields.Projects[j].HasUUID {
				projects[j].UUID = p.ProjectUuid.String()
			}
		}
		orgs[i] = OrganizationWithProjects{Name: org.Name, Role: org.Role, Projects: projects}
		if fields.HasUUID {
			orgs[i].UUID = org.OrganizationUuid.String()
		}
	}
	return orgs, nil
}

// StackDomainKey returns a DNS comparison key ignoring ASCII case and one final root dot.
// Keep the original domain for Portal requests and configuration values.
func StackDomainKey(domain string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, strings.TrimSuffix(domain, "."))
}

// FetchProjectEnvironments returns visible environments by project human ID.
func (c *Client) FetchProjectEnvironments(projectID string) ([]EnvironmentInfo, error) {
	result, err := c.ListProjectEnvironments(projectID)
	if err != nil {
		return nil, fmt.Errorf("list environments for project %q: %w", projectID, err)
	}
	envs := make([]EnvironmentInfo, len(result.Environments))
	seen := make(map[[2]string]bool)
	for i, e := range result.Environments {
		key := [2]string{e.EnvironmentId, StackDomainKey(e.StackDomain)}
		if seen[key] {
			return nil, fmt.Errorf("multiple environments match %q on stack %q", e.EnvironmentId, e.StackDomain)
		}
		seen[key] = true
		envs[i] = EnvironmentInfo{
			HumanID:     e.EnvironmentId,
			Name:        e.Name,
			Type:        EnvironmentType(e.EnvironmentType),
			HostingType: HostingType(e.HostingType),
			StackDomain: e.StackDomain,
		}
	}
	return envs, nil
}

// The generated model cannot distinguish missing fields from valid empty
// strings or the all-zero UUID. Check presence alongside the typed decode.
type environmentDetails struct{ ListEnvironmentsResponse }

func (d *environmentDetails) UnmarshalJSON(data []byte) error {
	duplicates, err := json.UnmarshalStrict(data, &d.ListEnvironmentsResponse, json.DisallowDuplicateFields)
	if err != nil {
		return err
	}
	if len(duplicates) != 0 {
		return fmt.Errorf("duplicate field in environment details")
	}
	var fields struct {
		Environments []struct {
			URL         *string `json:"url"`
			Domain      *string `json:"envDomain"`
			Project     string  `json:"projectUuid"`
			Environment string  `json:"environmentUuid"`
		} `json:"environments"`
	}
	if err := json.UnmarshalCaseSensitivePreserveInts(data, &fields); err != nil {
		return err
	}
	if d.Environments == nil {
		return fmt.Errorf("missing environments")
	}
	for i, e := range d.Environments {
		f := fields.Environments[i]
		if !cliUUIDPattern.MatchString(f.Project) || !cliUUIDPattern.MatchString(f.Environment) {
			return fmt.Errorf("invalid UUID in environments[%d]", i)
		}
		if f.URL == nil || f.Domain == nil ||
			e.EnvironmentId == "" || e.StackDomain == "" || e.CreatedAt == "" ||
			e.HostingType == "" || e.EnvironmentType == "" || e.Name == "" {
			return fmt.Errorf("missing required field in environments[%d]", i)
		}
	}
	return nil
}

// FetchEnvironmentsByHumanID returns all matching stacks unless a stack is specified.
func (c *Client) FetchEnvironmentsByHumanID(humanID, stackDomain string) ([]EnvironmentInfo, error) {
	if humanID == "" {
		return nil, fmt.Errorf("environment ID is required")
	}
	query := url.Values{"environmentId": {humanID}}
	if stackDomain != "" {
		query.Set("stackDomain", stackDomain)
	}
	result, err := cliGet[environmentDetails](c, "/api/cli/v1/environments?"+query.Encode())
	if err != nil {
		return nil, fmt.Errorf("look up environment: %w", err)
	}
	envs := make([]EnvironmentInfo, len(result.Environments))
	seen := make(map[string]bool)
	for i, e := range result.Environments {
		if e.EnvironmentId != humanID || (stackDomain != "" && e.StackDomain != stackDomain) {
			return nil, fmt.Errorf("unexpected environment ID or stack in Portal response")
		}
		key := StackDomainKey(e.StackDomain)
		if seen[key] {
			return nil, fmt.Errorf("multiple environments match %q on stack %q", humanID, e.StackDomain)
		}
		seen[key] = true
		envs[i] = EnvironmentInfo{
			UID:         e.EnvironmentUuid.String(),
			ProjectUID:  e.ProjectUuid.String(),
			Name:        e.Name,
			URL:         e.Url,
			CreatedAt:   e.CreatedAt,
			Type:        EnvironmentType(e.EnvironmentType),
			HumanID:     e.EnvironmentId,
			EnvDomain:   e.EnvDomain,
			StackDomain: e.StackDomain,
			HostingType: HostingType(e.HostingType),
		}
	}
	return envs, nil
}
