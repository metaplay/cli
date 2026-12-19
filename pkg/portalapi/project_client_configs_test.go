/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

const completeClientConfig = `{"connection":{"serverHost":"blue-game-dev.p1.example","serverPorts":[9339],"webSocketPorts":[9380],"tls":true,"cdnBaseUrl":"https://cdn/","publicWebApiUrl":"https://public/"},"adminApi":{"baseUrl":"https://admin/api/","oauth2":{"clientId":"id","clientSecret":"secret","audience":"aud","authorizationEndpoint":"https://auth","tokenEndpoint":"https://token","localCallback":"http://localhost/","useStateParameter":true}}}`

func TestListProjectClientConfigs(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("cli-api.openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/cli/v1/projects/{projectId}/client-configs"
	item := doc.Paths.Value(path)
	if item == nil || item.Get == nil || item.Get.OperationID != "listProjectClientConfigs" {
		t.Fatal("expected GET listProjectClientConfigs at " + path)
	}

	const body = `{"environments":[
		{"environmentId":"blue-game-dev","stackDomain":"p1.example","name":"Dev","environmentType":"development","clientConfig":` + completeClientConfig + `},
		{"environmentId":"blue-game-prod","stackDomain":"p1.example","name":"Prod","environmentType":"production","unavailable":{"kind":"no_role","reason":"You have no role on this environment"}}
	]}`
	schema := item.Get.Responses.Status(200).Value.Content.Get("application/json").Schema.Value
	if err := schema.VisitJSON(mustDecode(t, body)); err != nil {
		t.Fatalf("fixture does not match the contract: %v", err)
	}

	client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.RequestURI != strings.Replace(path, "{projectId}", "blue-game", 1) {
			t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})
	result, err := client.ListProjectClientConfigs("blue-game")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Environments) != 2 || result.Environments[0].ClientConfig.AdminApi.Oauth2.ClientId != "id" || result.Environments[1].Unavailable.Kind != NoRole {
		t.Fatalf("unexpected result %+v", result)
	}
}

// An environment that is both configured and unavailable, or neither, is never passed on to be written.
func TestListProjectClientConfigsRejectsAmbiguousEnvironments(t *testing.T) {
	for name, environment := range map[string]string{
		"neither": `{"environmentId":"a-b-c","stackDomain":"p1.example","name":"A","environmentType":"development"}`,
		"both":    `{"environmentId":"a-b-c","stackDomain":"p1.example","name":"A","environmentType":"development","unavailable":{"kind":"no_role","reason":"x"},"clientConfig":` + completeClientConfig + `}`,
		"no name": `{"environmentId":"a-b-c","stackDomain":"p1.example","name":"","environmentType":"development","unavailable":{"kind":"no_role","reason":"x"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			client := environmentClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"environments":[` + environment + `]}`))
			})
			if _, err := client.ListProjectClientConfigs("a-b"); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func mustDecode(t *testing.T, raw string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatal(err)
	}
	return value
}
