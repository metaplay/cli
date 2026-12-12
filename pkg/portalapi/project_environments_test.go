/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/metaplay/cli/internal/version"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/metahttp"
)

func environmentClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := metahttp.NewJSONClient(&auth.TokenSet{AccessToken: "test-token"}, server.URL)
	client.Resty.SetRetryWaitTime(time.Millisecond).SetRetryMaxWaitTime(time.Millisecond)
	return &Client{httpClient: client}
}

const environmentJSON = `{"environmentId":"blue-game-dev","name":"Dev","environmentType":"development","hostingType":"hosted","stackDomain":"stack.example.com"}`

func TestListProjectEnvironments(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("cli-api.openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/cli/v1/projects/{projectId}/environments"
	item := doc.Paths.Value(path)
	if item == nil || item.Get == nil || item.Get.OperationID != "listProjectEnvironments" {
		t.Fatal("expected GET listProjectEnvironments at " + path)
	}
	op := item.Get
	param := op.Parameters.GetByInAndName("path", "projectId")
	if param == nil || !param.Required || len(op.Parameters) != 1 || len(item.Parameters) != 0 || op.RequestBody != nil || op.Responses.Status(200) == nil {
		t.Fatal("expected one required path parameter, no body and a 200 response")
	}
	const id = "blue-game"
	if err := param.Schema.Value.VisitJSON(id); err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.RequestURI != strings.Replace(path, "{projectId}", id, 1) || r.Body != http.NoBody {
			t.Errorf("unexpected request %s %s (body length %d)", r.Method, r.RequestURI, r.ContentLength)
		}
		if r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("X-Application-Name") != "MetaplayCLI/"+version.AppVersion || r.Header.Get("Accept") != "application/json" {
			t.Error("missing or incorrect Portal headers")
		}
		if attempts.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		_, _ = fmt.Fprintf(w, `{"environments":[%s],"extra":true}`, strings.Replace(environmentJSON, "}", `,"future":1,"environmentID":"wrong"}`, 1))
	})
	result, err := client.ListProjectEnvironments(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Environments) != 1 || attempts.Load() != 2 {
		t.Fatal("expected one environment after one retry")
	}
	env := result.Environments[0]
	if env.EnvironmentId != "blue-game-dev" || env.Name != "Dev" || env.EnvironmentType != "development" || env.HostingType != "hosted" || env.StackDomain != "stack.example.com" {
		t.Fatalf("unexpected environment %+v", env)
	}
}

func TestListProjectEnvironments_EscapedIDAndEmptyList(t *testing.T) {
	client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/api/cli/v1/projects/a%2Fb%3Fc%23d%20e/environments" {
			t.Errorf("unescaped ID in %s", r.RequestURI)
		}
		_, _ = io.WriteString(w, `{"environments":[]}`)
	})
	if _, err := client.ListProjectEnvironments(""); err == nil {
		t.Fatal("accepted missing project ID")
	}
	result, err := client.ListProjectEnvironments("a/b?c#d e")
	if err != nil || result.Environments == nil || len(result.Environments) != 0 {
		t.Fatalf("expected empty list, got %+v, %v", result, err)
	}
}

func TestListProjectEnvironments_InvalidResponse(t *testing.T) {
	bodies := []string{
		"", "{", "null", "{}", `{"environments":null}`, `{"environments":[null]}`,
		`{"Environments":[]}`,
		`{"environments":[` + strings.Replace(environmentJSON, "environmentId", "environmentID", 1) + `]}`,
		`{"environments":[` + strings.Replace(environmentJSON, `"Dev"`, "null", 1) + `]}`,
		`{"environments":[` + strings.Replace(environmentJSON, `"Dev"`, `""`, 1) + `]}`,
		`{"environments":[` + environmentJSON + `,{}]}`,
	}
	for _, field := range []string{"environmentId", "name", "environmentType", "hostingType", "stackDomain"} {
		bodies = append(bodies, `{"environments":[`+strings.Replace(environmentJSON, field, "missing", 1)+`]}`)
	}
	for _, body := range bodies {
		client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) })
		if result, err := client.ListProjectEnvironments("blue-game"); err == nil || result != nil {
			t.Errorf("accepted %q", body)
		}
	}
}

func TestListProjectEnvironments_Errors(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, code string
	}{
		{404, `{"code":"PROJECT_NOT_FOUND","message":"hidden","extra":true}`, "PROJECT_NOT_FOUND"},
		{403, `{"code":"AGREEMENT_REQUIRED","message":"hidden"}`, "AGREEMENT_REQUIRED"},
		{403, `{"code":"FORBIDDEN","message":""}`, "FORBIDDEN"},
		{403, `{"code":"FORBIDDEN","Code":"AGREEMENT_REQUIRED","message":"hidden"}`, "FORBIDDEN"},
		{403, `{"Code":"FORBIDDEN","message":"hidden"}`, ""},
		{403, `{"code":"FORBIDDEN","Message":"hidden"}`, ""},
		{403, `{"code":"FUTURE","message":"hidden"}`, ""},
		{400, `{"message":"hidden"}`, ""},
		{403, `{"code":"FORBIDDEN"}`, ""},
		{403, `{"code":"FORBIDDEN","message":null}`, ""},
		{401, "<html>hidden</html>", ""},
		{409, `{"code":"ACCOUNT_CONFLICT",`, ""},
		{204, "", ""},
	} {
		client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		})
		result, err := client.ListProjectEnvironments("blue-game")
		httpErr, ok := errors.AsType[*metahttp.HTTPError](err)
		if !ok || httpErr.StatusCode != tc.status || result != nil || strings.Contains(err.Error(), "hidden") {
			t.Fatalf("%s: unexpected result %+v, error %v", tc.body, result, err)
		}
		apiErr, known := errors.AsType[*CLIAPIError](err)
		if known != (tc.code != "") || known && apiErr.Code != tc.code {
			t.Fatalf("%s: unexpected error %v", tc.body, err)
		}
	}
}
