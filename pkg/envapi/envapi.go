/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package envapi

import "encoding/json"

// DeploymentSecret contains only the public fields shared by both API versions.
type DeploymentSecret struct {
	Deployment    Deployment    `json:"deployment"`
	OAuth2Client  OAuth2Client  `json:"oauth2_client"`
	Observability Observability `json:"observability"`
}

type Deployment struct {
	AdminHostname        string `json:"admin_hostname"`
	AwsRegion            string `json:"aws_region"`
	CdnS3Fqdn            string `json:"cdn_s3_fqdn"`
	EcrRepo              string `json:"ecr_repo"`
	KubernetesNamespace  string `json:"kubernetes_namespace"`
	MetaplayInfraVersion string `json:"metaplay_infra_version"`
	S3BucketPublic       string `json:"s3_bucket_public"`
	ServerHostname       string `json:"server_hostname"`
	ServerPorts          []int  `json:"server_ports"`
	ServerTLS            bool   `json:"server_tls"`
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

// Older stacks report TLS via a certificate reference. Retain only the flag.
func (d *Deployment) UnmarshalJSON(data []byte) error {
	type fields Deployment
	var wire struct {
		fields
		ServerTLSCert string `json:"server_tls_cert"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*d = Deployment(wire.fields)
	if d.ServerPorts == nil {
		d.ServerPorts = []int{}
	}
	d.ServerTLS = d.ServerTLS || wire.ServerTLSCert != ""
	return nil
}

type OAuth2Client struct {
	ClientID    string `json:"client_id"`
	Domain      string `json:"domain"`
	EmailDomain string `json:"email_domain"`
}

type Observability struct {
	LokiEndpoint       string `json:"loki_endpoint"`
	PrometheusEndpoint string `json:"prometheus_endpoint"`
}
