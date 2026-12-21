/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/metaplay/cli/pkg/metahttp"
)

func TestCLIRequestContract(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("cli-api.openapi.json")
	if err != nil {
		t.Fatal(err)
	}

	const project = "blue-game"
	const environment = "blue-game-dev+test&one"
	const stack = "stack.example.com"
	const version = "91132d24-1066-4d38-827a-fdc78a80139c"
	agreement := AcceptAgreementAgreementId{0: 1, 6: 0x40, 8: 0x80}
	type parameter struct {
		in, name string
		required bool
		value    string
	}
	environments := func(domain string) []parameter {
		return []parameter{{"query", "environmentId", true, environment}, {"query", "stackDomain", false, domain}}
	}
	tests := []struct {
		operation, method, path string
		params                  []parameter
		call                    func(*Client) (any, error)
	}{
		{"listProjects", "GET", "/projects", nil,
			func(c *Client) (any, error) { return c.FetchUserOrgsAndProjects() }},
		{"listProjectEnvironments", "GET", "/projects/{projectId}/environments", []parameter{{"path", "projectId", true, project}},
			func(c *Client) (any, error) { return c.FetchProjectEnvironments(project) }},
		{"listProjectClientConfigs", "GET", "/projects/{projectId}/client-configs", []parameter{{"path", "projectId", true, project}},
			func(c *Client) (any, error) { return c.ListProjectClientConfigs(project) }},
		{"listEnvironments", "GET", "/environments", environments(""),
			func(c *Client) (any, error) { return c.FetchEnvironmentsByHumanID(environment, "") }},
		{"listEnvironments", "GET", "/environments", environments(stack),
			func(c *Client) (any, error) { return c.FetchEnvironmentsByHumanID(environment, stack) }},
		{"listAgreements", "GET", "/agreements", nil,
			func(c *Client) (any, error) { return c.ListAgreements(t.Context()) }},
		{"acceptAgreement", "PUT", "/agreements/{agreementId}", []parameter{{"path", "agreementId", true, agreement.String()}},
			func(c *Client) (any, error) { return c.AcceptAgreement(t.Context(), agreement) }},
		{"listSdkVersions", "GET", "/sdk/versions", nil,
			func(c *Client) (any, error) { return c.GetSdkVersions() }},
		{"getLatestSdkVersion", "GET", "/sdk/versions/latest", nil,
			func(c *Client) (any, error) { return c.GetLatestSdkVersionInfo() }},
		{"downloadSdkVersion", "GET", "/sdk/versions/{versionId}/download", []parameter{{"path", "versionId", true, version}},
			func(c *Client) (any, error) { return c.DownloadSdkByVersionID(t.TempDir(), version, nil) }},
	}
	for _, tc := range tests {
		t.Run(tc.operation, func(t *testing.T) {
			path := "/api/cli/v1" + tc.path
			item := doc.Paths.Value(path)
			if item == nil || item.GetOperation(tc.method) == nil {
				t.Fatalf("missing %s %s", tc.method, path)
			}
			op := item.GetOperation(tc.method)
			if op.OperationID != tc.operation || op.RequestBody != nil || len(item.Parameters) != 0 || len(op.Parameters) != len(tc.params) {
				t.Fatalf("unexpected operation, body or parameters for %s %s", tc.method, path)
			}
			query := url.Values{}
			for _, p := range tc.params {
				param := op.Parameters.GetByInAndName(p.in, p.name)
				if param == nil || param.Required != p.required {
					t.Fatalf("expected %s parameter %s (required=%t)", p.in, p.name, p.required)
				}
				if !p.required && p.value == "" {
					continue
				}
				if err := param.Schema.Value.VisitJSON(p.value); err != nil {
					t.Fatalf("%s: %v", p.name, err)
				}
				if p.in == "path" {
					path = strings.Replace(path, "{"+p.name+"}", url.PathEscape(p.value), 1)
				} else {
					query.Set(p.name, p.value)
				}
			}
			var requests atomic.Int32
			client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil || len(body) != 0 {
					t.Errorf("expected empty body, read %d bytes (error %v)", len(body), err)
				}
				gotQuery, err := url.ParseQuery(r.URL.RawQuery)
				if err != nil || r.Method != tc.method || r.URL.EscapedPath() != path || gotQuery.Encode() != query.Encode() {
					t.Errorf("got %s %s, want %s %s with query %q", r.Method, r.RequestURI, tc.method, path, query.Encode())
				}
				w.WriteHeader(http.StatusNotFound)
			})
			_, err := tc.call(client)
			if httpErr, ok := errors.AsType[*metahttp.HTTPError](err); !ok || httpErr.StatusCode != http.StatusNotFound {
				t.Errorf("want HTTP 404, got %v", err)
			}
			if n := requests.Load(); n != 1 {
				t.Errorf("got %d requests, want one without fallback", n)
			}
		})
	}
}
