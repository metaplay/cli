/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"encoding/json"
	"fmt"
	"strings"

	kjson "sigs.k8s.io/json"
)

// GetProjectEnvironmentStatus returns live environment status and creation options for a project UUID.
func (c *Client) GetProjectEnvironmentStatus(projectUUID string) (*GetProjectEnvironmentStatusResponse, error) {
	if !IsValidUUID(projectUUID) {
		return nil, fmt.Errorf("invalid project UUID")
	}
	result, err := cliGet[projectStatus](c, "/api/cli/v1/projects/"+projectUUID+"/environment-status")
	if err != nil {
		return nil, err
	}
	return result.forProject(projectUUID)
}

func (result *projectStatus) forProject(projectUUID string) (*GetProjectEnvironmentStatusResponse, error) {
	if !strings.EqualFold(result.ProjectUuid.String(), projectUUID) {
		return nil, fmt.Errorf("unexpected project UUID in Portal response")
	}
	for _, env := range result.Environments {
		if env.ProjectUuid != result.ProjectUuid || (env.ProjectId != nil && *env.ProjectId != result.ProjectId) {
			return nil, fmt.Errorf("unexpected project in Portal environment list")
		}
	}
	return &result.GetProjectEnvironmentStatusResponse, nil
}

// GetEnvironment returns live status for one environment UUID.
func (c *Client) GetEnvironment(environmentUUID string) (*GetEnvironmentResponse, error) {
	if !IsValidUUID(environmentUUID) {
		return nil, fmt.Errorf("invalid environment UUID")
	}
	result, err := cliGet[environmentStatus](c, "/api/cli/v1/environments/"+environmentUUID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(result.EnvironmentUuid.String(), environmentUUID) {
		return nil, fmt.Errorf("unexpected environment UUID in Portal response")
	}
	return &result.GetEnvironmentResponse, nil
}

// Both endpoints use the same wire format for an environment. Check presence
// before the generated types normalize UUIDs and default missing booleans to false.
type availabilityFields struct {
	Available *bool `json:"available"`
}

type statusFields struct {
	EnvironmentUUID string  `json:"environmentUuid"`
	ProjectUUID     string  `json:"projectUuid"`
	EnvironmentID   string  `json:"environmentId"`
	Name            *string `json:"name"`
	PortalURL       *string `json:"portalUrl"`
	StackDomain     *string `json:"stackDomain"`
	HostingType     *string `json:"hostingType"`
	EnvironmentType *string `json:"environmentType"`
	Lifecycle       string  `json:"lifecycle"`
	Infrastructure  struct {
		Status string `json:"status"`
	} `json:"infrastructure"`
	Deployment struct {
		Status string `json:"status"`
	} `json:"deployment"`
	Actions struct {
		EditEnvironment  availabilityFields `json:"editEnvironment"`
		ManageDeployment availabilityFields `json:"manageDeployment"`
		ManageMembers    availabilityFields `json:"manageMembers"`
	} `json:"actions"`
	Versions *struct {
		Helm   *struct{} `json:"helm"`
		SDK    *struct{} `json:"sdk"`
		Dotnet *struct{} `json:"dotnet"`
	} `json:"versions"`
}

func (s statusFields) valid() bool {
	return IsValidUUID(s.EnvironmentUUID) && IsValidUUID(s.ProjectUUID) &&
		s.EnvironmentID != "" && s.Name != nil && s.PortalURL != nil && s.StackDomain != nil &&
		s.HostingType != nil && s.EnvironmentType != nil && s.Lifecycle != "" &&
		s.Infrastructure.Status != "" && s.Deployment.Status != "" &&
		s.Actions.EditEnvironment.Available != nil && s.Actions.ManageDeployment.Available != nil &&
		s.Actions.ManageMembers.Available != nil &&
		(s.Versions == nil || (s.Versions.Helm != nil && s.Versions.SDK != nil && s.Versions.Dotnet != nil))
}

type environmentStatus struct{ GetEnvironmentResponse }

func (s *environmentStatus) UnmarshalJSON(data []byte) error {
	var fields statusFields
	if kjson.UnmarshalCaseSensitivePreserveInts(data, &fields) != nil || !fields.valid() {
		return fmt.Errorf("invalid environment status")
	}
	return kjson.UnmarshalCaseSensitivePreserveInts(data, &s.GetEnvironmentResponse)
}

type projectStatus struct {
	GetProjectEnvironmentStatusResponse
}

func (s *projectStatus) UnmarshalJSON(data []byte) error {
	if err := kjson.UnmarshalCaseSensitivePreserveInts(data, &s.GetProjectEnvironmentStatusResponse); err != nil {
		return err
	}
	var fields struct {
		ProjectUUID       string             `json:"projectUuid"`
		PortalURL         *string            `json:"portalUrl"`
		CreateEnvironment availabilityFields `json:"createEnvironment"`
		Environments      []statusFields     `json:"environments"`
		CreationOptions   []struct {
			Size           *string         `json:"size"`
			AvailableCount json.RawMessage `json:"availableCount"`
		} `json:"creationOptions"`
	}
	if err := kjson.UnmarshalCaseSensitivePreserveInts(data, &fields); err != nil {
		return err
	}
	if !IsValidUUID(fields.ProjectUUID) || s.ProjectId == "" || fields.PortalURL == nil ||
		fields.CreateEnvironment.Available == nil || s.Environments == nil || s.CreationOptions == nil {
		return fmt.Errorf("missing required project field")
	}
	for _, env := range fields.Environments {
		if !env.valid() {
			return fmt.Errorf("invalid environment status")
		}
	}
	for i, option := range s.CreationOptions {
		// availableCount is required but may explicitly be null.
		f := fields.CreationOptions[i]
		if option.OptionId == "" || option.Source == "" || option.Family == "" || f.Size == nil ||
			f.AvailableCount == nil || (option.AvailableCount != nil && *option.AvailableCount < 0) || option.Blockers == nil {
			return fmt.Errorf("invalid creation option")
		}
	}
	return nil
}
