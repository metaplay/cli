/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"fmt"
	"net/url"
)

// ListProjectEnvironments returns the visible environments for a project human ID.
func (c *Client) ListProjectEnvironments(projectID ListProjectEnvironmentsProjectId) (*ListProjectEnvironmentsResponse, error) {
	if projectID == "" {
		return nil, fmt.Errorf("project ID is required")
	}
	path := "/api/cli/v1/projects/" + url.PathEscape(projectID) + "/environments"
	result, err := cliGet[ListProjectEnvironmentsResponse](c, path)
	if err != nil {
		return nil, err
	}
	// An empty array is valid. Missing and null both decode as nil.
	if result.Environments == nil {
		return nil, fmt.Errorf("missing environments in Portal response")
	}
	for i, env := range result.Environments {
		// All five strings have minLength 1.
		if env.EnvironmentId == "" || env.EnvironmentType == "" || env.HostingType == "" || env.Name == "" || env.StackDomain == "" {
			return nil, fmt.Errorf("missing or empty required field in environments[%d]", i)
		}
	}
	return result, nil
}
