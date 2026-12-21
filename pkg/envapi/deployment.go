/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package envapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/metaplay/cli/internal/tenantapi"
	"github.com/metaplay/cli/pkg/metahttp"
)

// deploymentDetails maps the v1 route's record onto the legacy shape, which
// environment-info prints. Both routes serve the same metaplay-deployment Secret.
func deploymentDetails(d tenantapi.TenantDeploymentDetails) DeploymentSecret {
	return DeploymentSecret{
		Deployment: Deployment{
			AdminHostname: d.AdminHostname, AdminTLSCert: d.AdminTLSCert, AwsRegion: d.AwsRegion,
			CdnDistributionArn: d.CdnDistributionArn, CdnDistributionID: d.CdnDistributionID, CdnS3Fqdn: d.CdnS3Fqdn,
			EcrRepo: d.EcrRepo, GameserverAdminIamRole: d.GameserverAdminIamRole, GameserverIamRole: d.GameserverIamRole,
			GameserverServiceAccount: d.GameserverServiceAccount, KubernetesNamespace: d.KubernetesNamespace,
			MetaplayInfraVersion: d.MetaplayInfraVersion, S3BucketPrivate: d.S3BucketPrivate, S3BucketPublic: d.S3BucketPublic,
			ServerHostname: d.ServerHostname, ServerPorts: d.ServerPorts, ServerTLSCert: d.ServerTLSCert, ServerTLS: d.ServerTLS,
		},
		Format: d.Format,
		OAuth2Client: OAuth2Client{
			AuthProvider: d.OauthAuthProvider, Audience: d.OauthAudience, ClientID: d.OauthClientID, ClientSecret: d.OauthClientSecret,
			Domain: d.OauthDomain, EmailDomain: d.OauthEmailDomain, Issuer: d.OauthIssuer, LogoutRedirectUri: d.OauthLogoutRedirectURI,
			RolesClaim: d.OauthRolesClaim, RolePrefix: d.OauthRolePrefix, LocalCallback: d.OauthLocalCallback,
			AdditionalScopes: d.OauthAdditionalScopes,
		},
		Observability: Observability{
			LokiEndpoint: d.LokiEndpoint, LokiPassword: d.LokiPassword, LokiUsername: d.LokiUsername,
			PrometheusEndpoint: d.PrometheusEndpoint, PrometheusPassword: d.PrometheusPassword, PrometheusUsername: d.PrometheusUsername,
		},
		Type: d.Type,
	}
}

func (target *TargetEnvironment) getDetails(expectedStatuses ...int) (*DeploymentSecret, error) {
	return target.readDetails(context.Background(), expectedStatuses...)
}

func (target *TargetEnvironment) readDetails(ctx context.Context, expectedStatuses ...int) (*DeploymentSecret, error) {
	v1, err := target.useTenantV1(ctx, "tenantDeployment")
	if err != nil {
		return nil, err
	}
	client := target.StackApiClient.WithSensitiveResponse()
	if v1 {
		req, err := tenantapi.NewTenantDeploymentV1Request("/", target.HumanID)
		if err != nil {
			return nil, err
		}
		d, err := metahttp.RequestExpectingContext[tenantapi.TenantDeploymentDetails](ctx, client, req.Method, req.URL.RequestURI(), nil, "", expectedStatuses...)
		if err != nil {
			return nil, err
		}
		details := deploymentDetails(d)
		return &details, nil
	}
	details, err := metahttp.RequestExpectingContext[DeploymentSecret](ctx, client, http.MethodGet, "/v0/deployments/"+target.HumanID, nil, "", expectedStatuses...)
	if err != nil {
		return nil, err
	}
	return &details, nil
}

// InspectDeployment returns only a status and coordinates for optional reads.
func (target *TargetEnvironment) InspectDeployment(ctx context.Context) (*Deployment, int) {
	details, err := target.readDetails(ctx)
	if err != nil {
		if httpErr, ok := errors.AsType[*metahttp.HTTPError](err); ok {
			return nil, httpErr.StatusCode
		}
		return nil, 0
	}
	return &details.Deployment, http.StatusOK
}
