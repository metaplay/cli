/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

const projectListJSON = `{"organizations":[{"name":"Games","role":"admin","projects":[{"projectId":"blue-game","name":"Blue","tier":"pre-launch","projectID":"ignore"}]},{"name":"Empty","role":"member","projects":[]}],"extra":true}`

const detailsJSON = `{"environmentId":"blue-game-dev","name":"Dev","environmentUuid":"11111111-1111-4111-8111-111111111111","projectUuid":"22222222-2222-4222-8222-222222222222","environmentType":"development","hostingType":"self-hosted","createdAt":"2025-03-01","envDomain":"","url":"","stackDomain":"a.example.com","extra":true}`

func TestFetchUserOrgsAndProjects(t *testing.T) {
	for _, tc := range []struct {
		body  string
		count int
	}{{projectListJSON, 2}, {`{"organizations":[]}`, 0}} {
		c := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.RequestURI != "/api/cli/v1/projects" || r.Header.Get("Authorization") != "Bearer test-token" {
				t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
			}
			_, _ = io.WriteString(w, tc.body)
		})
		orgs, err := c.FetchUserOrgsAndProjects()
		if err != nil || len(orgs) != tc.count || orgs == nil {
			t.Fatalf("got %+v, %v", orgs, err)
		}
		if tc.count > 0 && (orgs[0].Name != "Games" || orgs[0].Role != "admin" || len(orgs[0].Projects) != 1 || orgs[0].Projects[0] != (ProjectInfo{HumanID: "blue-game", Name: "Blue", Type: ProjectTierPreLaunch}) || len(orgs[1].Projects) != 0) {
			t.Fatalf("got %+v", orgs)
		}
	}
}

func TestFetchEnvironmentInfoByHumanID(t *testing.T) {
	other := strings.Replace(detailsJSON, "a.example.com", "b.example.com", 1)
	c := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("expected authenticated GET")
		}
		switch r.RequestURI {
		case "/api/cli/v1/environments?environmentId=blue-game-dev":
			_, _ = fmt.Fprintf(w, `{"environments":[%s,%s]}`, detailsJSON, other)
		case "/api/cli/v1/environments?environmentId=blue-game-dev&stackDomain=b.example.com":
			_, _ = fmt.Fprintf(w, `{"environments":[%s]}`, other)
		case "/api/cli/v1/environments?environmentId=missing%26id":
			_, _ = io.WriteString(w, `{"environments":[]}`)
		default:
			t.Errorf("unexpected request %s", r.RequestURI)
		}
	})
	if matches, err := c.FetchEnvironmentsByHumanID("blue-game-dev", ""); err != nil || len(matches) != 2 {
		t.Fatalf("matches %+v, %v", matches, err)
	}
	if _, err := c.FetchEnvironmentInfoByHumanID("blue-game-dev", ""); err == nil || !strings.Contains(err.Error(), "Multiple") {
		t.Fatalf("expected ambiguity, got %v", err)
	}
	if _, err := c.FetchEnvironmentInfoByHumanID("missing&id", ""); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected missing environment, got %v", err)
	}
	env, err := c.FetchEnvironmentInfoByHumanID("blue-game-dev", "b.example.com")
	if err != nil || env.StackDomain != "b.example.com" || env.UID != "11111111-1111-4111-8111-111111111111" || env.ProjectUID != "22222222-2222-4222-8222-222222222222" || env.Type != EnvironmentTypeDevelopment || env.HostingType != HostingTypeSelfHosted || env.CreatedAt != "2025-03-01" {
		t.Fatalf("got %+v, %v", env, err)
	}
}

func TestInvalidProjectAndEnvironmentResponses(t *testing.T) {
	for _, field := range []string{"organizations", "name", "role", "projects", "projectId", "tier"} {
		body := strings.Replace(projectListJSON, field, strings.ToUpper(field), 1)
		c := environmentClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) })
		if _, err := c.FetchUserOrgsAndProjects(); err == nil {
			t.Errorf("accepted missing %s", field)
		}
	}
	invalid := []string{`{"environments":null}`, `{"environments":[` + detailsJSON + "," + detailsJSON + `]}`, strings.Replace(`{"environments":[`+detailsJSON+`]}`, "a.example.com", "b.example.com", 1)}
	for _, field := range []string{"environments", "environmentId", "environmentUuid", "projectUuid", "name", "url", "createdAt", "environmentType", "envDomain", "stackDomain", "hostingType"} {
		invalid = append(invalid, strings.Replace(`{"environments":[`+detailsJSON+`]}`, field, strings.ToUpper(field), 1))
	}
	for _, body := range invalid {
		c := environmentClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) })
		if _, err := c.FetchEnvironmentsByHumanID("blue-game-dev", "a.example.com"); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestDiscoveryRejectsDuplicateUUIDs(t *testing.T) {
	projects := strings.Replace(projectListJSON, `"tier"`, `"projectUuid":"`+statusProjectUUID+`","projectUuid":"`+statusEnvironmentUUID+`","tier"`, 1)
	client := statusClient(t, "/api/cli/v1/projects", projects)
	if _, err := client.FetchUserOrgsAndProjects(); err == nil {
		t.Error("accepted duplicate project UUID")
	}
	details := strings.Replace(detailsJSON, `"environmentUuid"`, `"environmentUuid":"`+statusEnvironmentUUID+`","environmentUuid"`, 1)
	client = statusClient(t, "/api/cli/v1/environments?environmentId=blue-game-dev", `{"environments":[`+details+`]}`)
	if _, err := client.FetchEnvironmentsByHumanID("blue-game-dev", ""); err == nil {
		t.Error("accepted duplicate environment UUID")
	}
}

func TestEnvironmentWireUUIDs(t *testing.T) {
	for _, id := range []string{"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"} {
		for _, tc := range []struct {
			value string
			valid bool
		}{
			{strings.ReplaceAll(id, "-", ""), false},
			{"11111111-1111-9111-8111-111111111111", false},
			{"00000000-0000-0000-0000-000000000000", true},
			{"ffffffff-ffff-ffff-ffff-ffffffffffff", true},
		} {
			body := strings.Replace(detailsJSON, id, tc.value, 1)
			client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprintf(w, `{"environments":[%s]}`, body) })
			if _, err := client.FetchEnvironmentsByHumanID("blue-game-dev", ""); (err == nil) != tc.valid {
				t.Errorf("UUID %q in place of %s: %v", tc.value, id, err)
			}
		}
	}
}

func TestFetchUserOrgsAndProjectsUUIDs(t *testing.T) {
	const orgID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const projectID = "22222222-2222-4222-8222-222222222222"
	const zero = "00000000-0000-0000-0000-000000000000"
	for _, tc := range []struct {
		name, org, project, wantOrg, wantProject string
	}{
		{"both", strings.ToUpper(orgID), projectID, orgID, projectID},
		{"legacy", "", "", "", ""},
		{"organization only", orgID, "", orgID, ""},
		{"project only", "", projectID, "", projectID},
		{"explicit zero", zero, zero, zero, zero},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := projectListJSON
			if tc.org != "" {
				body = strings.Replace(body, `"role"`, `"organizationUuid":"`+tc.org+`","role"`, 1)
			}
			if tc.project != "" {
				body = strings.Replace(body, `"tier"`, `"projectUuid":"`+tc.project+`","tier"`, 1)
			}
			c := environmentClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) })
			orgs, err := c.FetchUserOrgsAndProjects()
			if err != nil || len(orgs) != 2 || len(orgs[0].Projects) != 1 || orgs[0].UUID != tc.wantOrg || orgs[1].UUID != "" || orgs[0].Projects[0].UUID != tc.wantProject || orgs[0].Projects[0].HumanID != "blue-game" {
				t.Fatalf("got %+v, %v", orgs, err)
			}
		})
	}
}

func TestFetchUserOrgsAndProjectsInvalidUUIDs(t *testing.T) {
	for field, before := range map[string]string{"organizationUuid": `"role"`, "projectUuid": `"tier"`} {
		for _, value := range []string{`null`, `""`, `"bad"`, `"22222222222242228222222222222222"`, `"22222222-2222-9222-8222-222222222222"`} {
			body := strings.Replace(projectListJSON, before, `"`+field+`":`+value+","+before, 1)
			c := environmentClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) })
			if _, err := c.FetchUserOrgsAndProjects(); err == nil {
				t.Errorf("accepted %s = %s", field, value)
			}
		}
	}
}

func TestFetchEnvironmentsByHumanID_EquivalentStacks(t *testing.T) {
	other := strings.Replace(detailsJSON, "a.example.com", "A.Example.com.", 1)
	c := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"environments":[%s,%s]}`, detailsJSON, other)
	})
	if _, err := c.FetchEnvironmentsByHumanID("blue-game-dev", ""); err == nil || !strings.Contains(err.Error(), "multiple environments match") {
		t.Fatalf("expected duplicate stack error, got %v", err)
	}
}

func TestStackDomainKey(t *testing.T) {
	if StackDomainKey("İ.example.com") == StackDomainKey("i.example.com") {
		t.Error("non-ASCII letter matched ASCII i")
	}
	if StackDomainKey("a.example.com..") == StackDomainKey("a.example.com") {
		t.Error("ignored more than one trailing dot")
	}
}
