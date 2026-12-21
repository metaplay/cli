/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"fmt"
	"net/url"
)

// ListProjectClientConfigs returns, for each environment the caller can see in a project, what a game client
// needs to reach it, or why that is not available. An environment the caller cannot see is absent.
func (c *Client) ListProjectClientConfigs(projectID ListProjectClientConfigsProjectId) (*ListProjectClientConfigsResponse, error) {
	if projectID == "" {
		return nil, fmt.Errorf("project ID is required")
	}
	path := "/api/cli/v1/projects/" + url.PathEscape(projectID) + "/client-configs"
	result, err := cliGet[ListProjectClientConfigsResponse](c, path)
	if err != nil {
		return nil, err
	}
	// An empty array is valid. Missing and null both decode as nil.
	if result.Environments == nil {
		return nil, fmt.Errorf("missing environments in Portal response")
	}
	seen := make(map[[2]string]bool)
	for i, env := range result.Environments {
		// All four strings have minLength 1.
		if env.EnvironmentId == "" || env.StackDomain == "" || env.EnvironmentType == "" || env.Name == "" {
			return nil, fmt.Errorf("missing or empty required field in environments[%d]", i)
		}
		// The same human ID can exist on two stacks, so the two together identify an environment.
		key := [2]string{env.EnvironmentId, StackDomainKey(env.StackDomain)}
		if seen[key] {
			return nil, fmt.Errorf("duplicate environment %q on stack %q in Portal response", env.EnvironmentId, env.StackDomain)
		}
		seen[key] = true
		// Exactly one of the two is present, so an environment is never both configured and unavailable.
		if (env.ClientConfig == nil) == (env.Unavailable == nil) {
			return nil, fmt.Errorf("environments[%d] must have either a client config or an unavailable reason", i)
		}
	}
	return result, nil
}
