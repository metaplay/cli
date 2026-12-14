/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/go-resty/resty/v2"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/envapi"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
)

// The direct response also contains credentials. Only expose deployment coordinates.
type environmentDetailsOutput struct {
	Available      bool   `json:"available"`
	Reason         string `json:"reason,omitempty"`
	AdminHostname  string `json:"adminHostname,omitempty"`
	ServerHostname string `json:"serverHostname,omitempty"`
	ServerPorts    []int  `json:"serverPorts,omitempty"`
	Namespace      string `json:"namespace,omitempty"`
	Region         string `json:"region,omitempty"`
	InfraVersion   string `json:"infraVersion,omitempty"`
}

func readEnvironmentDetails(ctx context.Context, tokens *auth.TokenSet, env *portalapi.GetEnvironmentResponse) *environmentDetailsOutput {
	unavailable := &environmentDetailsOutput{Reason: "unavailable"}
	if len(validation.IsDNS1123Subdomain(env.StackDomain)) != 0 || metaproj.ValidateEnvironmentID(portalapi.HostingTypeSelfHosted, env.EnvironmentId) != nil {
		return unavailable
	}
	// A matching custom provider requires the direct command's project login.
	// Never send the Portal session to that stack as a fallback.
	checkout, err := readEnvironmentCheckout()
	if err != nil {
		return unavailable
	}
	if checkout != nil {
		for _, local := range checkout.Environments {
			if local.HumanID == env.EnvironmentId && sameStackDomain(local.StackDomain, env.StackDomain) && !isDefaultAuthProviderName(local.AuthProvider) {
				return &environmentDetailsOutput{Reason: "project_auth_required"}
			}
		}
	}
	target := envapi.NewTargetEnvironment(tokens, env.StackDomain, env.EnvironmentId)
	// Keep stack error bodies out of both output streams. A stack outage must not
	// discard a successful Portal observation or wait indefinitely.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client := target.StackApiClient.Resty.SetRetryCount(0).SetRedirectPolicy(resty.NoRedirectPolicy())
	response, err := client.R().SetContext(ctx).Get("/v0/deployments/" + target.HumanID)
	if err != nil {
		return unavailable
	}
	switch response.StatusCode() {
	case http.StatusUnauthorized, http.StatusForbidden:
		return &environmentDetailsOutput{Reason: "restricted"}
	case http.StatusOK:
		var result struct {
			Deployment *envapi.Deployment `json:"deployment"`
		}
		if json.Unmarshal(response.Body(), &result) != nil || result.Deployment == nil {
			return unavailable
		}
		d := result.Deployment
		if d.AdminHostname == "" && d.ServerHostname == "" && d.KubernetesNamespace == "" && d.AwsRegion == "" && d.MetaplayInfraVersion == "" && len(d.ServerPorts) == 0 {
			return unavailable
		}
		return &environmentDetailsOutput{Available: true, AdminHostname: d.AdminHostname, ServerHostname: d.ServerHostname, ServerPorts: d.ServerPorts, Namespace: d.KubernetesNamespace, Region: d.AwsRegion, InfraVersion: d.MetaplayInfraVersion}
	default:
		return unavailable
	}
}

func (d *environmentDetailsOutput) writeText(w io.Writer) error {
	if d.Reason == "project_auth_required" {
		_, err := fmt.Fprintln(w, "\nUse metaplay get environment-info with the local target and its configured login for stack details.")
		return err
	}
	if !d.Available {
		_, err := fmt.Fprintf(w, "\nStack details %s. Check stack access and retry with --details.\n", d.Reason)
		return err
	}
	if _, err := fmt.Fprintln(w, "\nStack details"); err != nil {
		return err
	}
	ports := ""
	if len(d.ServerPorts) > 0 {
		ports = intListToStr(d.ServerPorts)
	}
	for _, item := range [][2]string{{"Admin host", d.AdminHostname}, {"Server host", d.ServerHostname}, {"Server ports", ports}, {"Namespace", d.Namespace}, {"Region", d.Region}, {"Infrastructure version", d.InfraVersion}} {
		if item[1] != "" {
			if _, err := fmt.Fprintf(w, "  %-24s %s\n", item[0], item[1]); err != nil {
				return err
			}
		}
	}
	return nil
}
