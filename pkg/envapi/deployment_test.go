/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package envapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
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

// fullLegacyDeployment is a metaplay-deployment record with every field set,
// as the legacy route serves it.
const fullLegacyDeployment = `{"deployment":{"admin_hostname":"admin","admin_tls_cert":"admin-cert","aws_region":"region",
	"cdn_distribution_arn":"cdn-arn","cdn_distribution_id":"cdn-id","cdn_s3_fqdn":"cdn","ecr_repo":"repo",
	"gameserver_admin_iam_role":"admin-role","gameserver_iam_role":"role","gameserver_service_account":"account",
	"kubernetes_namespace":"game-dev","metaplay_infra_version":"1","s3_bucket_private":"private","s3_bucket_public":"assets",
	"server_hostname":"server","server_ports":[9339],"server_tls_cert":"server-cert"},
	"format":"1",
	"oauth2_client":{"auth_provider":"provider","audience":"audience","client_id":"app","client_secret":"secret",
	"domain":"login","email_domain":"example.com","issuer":"issuer","logout_redirect_uri":"logout","roles_claim":"roles",
	"role_prefix":"prefix","local_callback":"callback","additional_scopes":["scope"]},
	"observability":{"loki_endpoint":"logs","loki_password":"loki-secret","loki_username":"loki-user",
	"prometheus_endpoint":"metrics","prometheus_password":"prometheus-secret","prometheus_username":"prometheus-user"},
	"type":"aws"}`

// The legacy route serves the whole Secret, and environment-info prints what
// it decodes. Every field it has carried must survive the round trip.
func TestLegacyDeploymentJSONKeepsEveryField(t *testing.T) {
	legacy := fullLegacyDeployment
	var details DeploymentSecret
	if err := json.Unmarshal([]byte(legacy), &details); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(details)
	if err != nil {
		t.Fatal(err)
	}
	var want, got map[string]any
	if err := json.Unmarshal([]byte(legacy), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	// The flag is derived from the certificate reference and printed beside it.
	want["deployment"].(map[string]any)["server_tls"] = true
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("legacy deployment JSON changed:\n got %s\nwant %s", encoded, legacy)
	}
}

// The v1 route serves the same record under its own names. Mapped onto the
// legacy shape, it must print exactly what the legacy route does.
func TestV1DeploymentJSONMatchesLegacy(t *testing.T) {
	const v1 = `{"adminHostname":"admin","adminTlsCert":"admin-cert","awsRegion":"region",
	"cdnDistributionArn":"cdn-arn","cdnDistributionId":"cdn-id","cdnS3Fqdn":"cdn","ecrRepo":"repo",
	"gameserverAdminIamRole":"admin-role","gameserverIamRole":"role","gameserverServiceAccount":"account",
	"kubernetesNamespace":"game-dev","metaplayInfraVersion":"1","s3BucketPrivate":"private","s3BucketPublic":"assets",
	"serverHostname":"server","serverPorts":[9339],"serverTls":true,"serverTlsCert":"server-cert",
	"oauthAuthProvider":"provider","oauthAudience":"audience","oauthClientId":"app","oauthClientSecret":"secret",
	"oauthDomain":"login","oauthEmailDomain":"example.com","oauthIssuer":"issuer","oauthLogoutRedirectUri":"logout",
	"oauthRolesClaim":"roles","oauthRolePrefix":"prefix","oauthLocalCallback":"callback","oauthAdditionalScopes":["scope"],
	"lokiEndpoint":"logs","lokiUsername":"loki-user","lokiPassword":"loki-secret",
	"prometheusEndpoint":"metrics","prometheusUsername":"prometheus-user","prometheusPassword":"prometheus-secret",
	"format":"1","type":"aws"}`
	var wire tenantapi.TenantDeploymentDetails
	if err := json.Unmarshal([]byte(v1), &wire); err != nil {
		t.Fatal(err)
	}
	var legacy DeploymentSecret
	if err := json.Unmarshal([]byte(fullLegacyDeployment), &legacy); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(deploymentDetails(wire))
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("v1 deployment JSON differs from legacy:\n got %s\nwant %s", got, want)
	}
}
