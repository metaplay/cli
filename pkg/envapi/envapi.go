/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package envapi

import "encoding/json"

// DeploymentSecret is the environment's `metaplay-deployment` Secret, as the
// stack serves it. `metaplay get environment-info --format=json` prints all of
// it, so a field removed here disappears from that command's output.
type DeploymentSecret struct {
	Deployment    Deployment    `json:"deployment"`
	Format        string        `json:"format"`
	OAuth2Client  OAuth2Client  `json:"oauth2_client"`
	Observability Observability `json:"observability"`
	Type          string        `json:"type"`
}

type Deployment struct {
	AdminHostname            string `json:"admin_hostname"`
	AdminTLSCert             string `json:"admin_tls_cert"`
	AwsRegion                string `json:"aws_region"`
	CdnDistributionArn       string `json:"cdn_distribution_arn"`
	CdnDistributionID        string `json:"cdn_distribution_id"`
	CdnS3Fqdn                string `json:"cdn_s3_fqdn"`
	EcrRepo                  string `json:"ecr_repo"`
	GameserverAdminIamRole   string `json:"gameserver_admin_iam_role"`
	GameserverIamRole        string `json:"gameserver_iam_role"`
	GameserverServiceAccount string `json:"gameserver_service_account"`
	KubernetesNamespace      string `json:"kubernetes_namespace"`
	MetaplayInfraVersion     string `json:"metaplay_infra_version"`
	S3BucketPrivate          string `json:"s3_bucket_private"`
	S3BucketPublic           string `json:"s3_bucket_public"`
	ServerHostname           string `json:"server_hostname"`
	ServerPorts              []int  `json:"server_ports"`
	ServerTLSCert            string `json:"server_tls_cert"`
	// ServerTLS reports whether the game server serves TLS. Stacks without the
	// flag report it through ServerTLSCert instead.
	ServerTLS bool `json:"server_tls"`

	// Where the environment hosts web clients: the URL they are served at, and
	// the bucket and key prefix behind it. Only stacks that host web clients
	// apart from the public CDN's root report these; elsewhere they are empty.
	// The names are as proposed to the infra team, not yet served by any stack.
	ClientS3Bucket string `json:"client_s3_bucket,omitempty"`
	ClientS3Prefix string `json:"client_s3_prefix,omitempty"`
	ClientURL      string `json:"client_url,omitempty"`

	// How a web client reaches the game server, where the stack reports it:
	// the WebSocket ports of ServerHostname, and the PublicWebApi's URL. Not
	// yet served by any stack, under names as proposed to the infra team.
	ServerWebSocketPorts []int  `json:"server_websocket_ports,omitempty"`
	PublicWebApiURL      string `json:"public_web_api_url,omitempty"`
}

// UnmarshalJSON derives ServerTLS for stacks that report only ServerTLSCert.
func (d *Deployment) UnmarshalJSON(data []byte) error {
	type fields Deployment
	if err := json.Unmarshal(data, (*fields)(d)); err != nil {
		return err
	}
	if d.ServerPorts == nil {
		d.ServerPorts = []int{}
	}
	d.ServerTLS = d.ServerTLS || d.ServerTLSCert != ""
	return nil
}

type OAuth2Client struct {
	AuthProvider      string   `json:"auth_provider"`
	Audience          string   `json:"audience"`
	ClientID          string   `json:"client_id"`
	ClientSecret      string   `json:"client_secret"`
	Domain            string   `json:"domain"`
	EmailDomain       string   `json:"email_domain"`
	Issuer            string   `json:"issuer"`
	LogoutRedirectUri string   `json:"logout_redirect_uri"`
	RolesClaim        string   `json:"roles_claim"`
	RolePrefix        string   `json:"role_prefix"`
	LocalCallback     string   `json:"local_callback"`
	AdditionalScopes  []string `json:"additional_scopes"`
}

type Observability struct {
	LokiEndpoint       string `json:"loki_endpoint"`
	LokiPassword       string `json:"loki_password"`
	LokiUsername       string `json:"loki_username"`
	PrometheusEndpoint string `json:"prometheus_endpoint"`
	PrometheusPassword string `json:"prometheus_password"`
	PrometheusUsername string `json:"prometheus_username"`
}
