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

func deploymentDetails(d tenantapi.TenantDeploymentDetails) DeploymentSecret {
	return DeploymentSecret{
		Deployment: Deployment{
			AdminHostname: d.AdminHostname, ServerHostname: d.ServerHostname, ServerPorts: d.ServerPorts,
			ServerTLS: d.ServerTLS, KubernetesNamespace: d.KubernetesNamespace, AwsRegion: d.AwsRegion,
			MetaplayInfraVersion: d.MetaplayInfraVersion, CdnS3Fqdn: d.CdnS3Fqdn,
			EcrRepo: d.EcrRepo, S3BucketPublic: d.S3BucketPublic,
		},
		Observability: Observability{PrometheusEndpoint: d.PrometheusEndpoint, LokiEndpoint: d.LokiEndpoint},
		OAuth2Client:  OAuth2Client{Domain: d.OauthDomain, ClientID: d.OauthClientID, EmailDomain: d.OauthEmailDomain},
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
