/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package envapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/metaplay/cli/internal/tenantapi"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/metahttp"
)

func TestDeploymentDetailsV1(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/tenant/v1/game-dev/capabilities":
			_, _ = io.WriteString(w, `{"capabilities":{"tenantDeployment":["v1"]}}`)
		case "/tenant/v1/game-dev/deployment":
			_, _ = io.WriteString(w, `{"adminHostname":"admin","serverHostname":"server","serverPorts":[9339],"serverTls":true,
 "kubernetesNamespace":"game-dev","awsRegion":"region","metaplayInfraVersion":"1","cdnS3Fqdn":"cdn",
 "ecrRepo":"repo","s3BucketPublic":"assets","prometheusEndpoint":"metrics","lokiEndpoint":"logs",
 "oauthDomain":"login","oauthClientId":"app","oauthEmailDomain":"example.com"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	target := TargetEnvironment{HumanID: "game-dev", StackApiBaseURL: server.URL, StackApiClient: metahttp.NewJSONClient(&auth.TokenSet{}, server.URL)}
	details, err := target.GetDetails()
	if err != nil {
		t.Fatal(err)
	}
	d := details.Deployment
	if !d.ServerTLS || d.CdnS3Fqdn != "cdn" || d.EcrRepo != "repo" || d.S3BucketPublic != "assets" || d.AwsRegion != "region" || details.Observability.LokiEndpoint != "logs" || details.OAuth2Client.ClientID != "app" {
		t.Errorf("missing deployment settings: %+v", details)
	}
}

func TestPublicDeploymentJSON(t *testing.T) {
	var legacy DeploymentSecret
	if err := json.Unmarshal([]byte(`{"deployment":{"server_ports":null,"server_tls_cert":"private-value"},"oauth2_client":{"client_secret":"private-value"},"observability":{"loki_password":"private-value"}}`), &legacy); err != nil {
		t.Fatal(err)
	}
	current := deploymentDetails(tenantapi.TenantDeploymentDetails{ServerPorts: []int{}, ServerTLS: true})
	a, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Fatalf("public deployment JSON differs: %s vs %s", a, b)
	}
}
