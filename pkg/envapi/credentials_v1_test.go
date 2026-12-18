/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package envapi

import (
	"errors"
	"io"
	"net/http"
	"testing"
)

func TestTenantCredentialRequests(t *testing.T) {
	const base = "/tenant/v1/lovely-wombats-build-nimbly/"
	env := credentialTestEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET " + base + "capabilities":
			_, _ = io.WriteString(w, `{"capabilities":{"tenantKubernetesCredentials":["v1"],"tenantAwsCredentials":["v1"],"tenantRegistryCredentials":["v1"]}}`)
		case "POST " + base + "credentials/k8s":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "config")
		case "POST " + base + "credentials/k8s?type=execcredential":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, `{"kind":"ExecCredential"}`)
		case "POST " + base + "credentials/aws":
			_, _ = io.WriteString(w, `{"AccessKeyId":"key","SecretAccessKey":"secret","SessionToken":"token","Expiration":"2030-01-01T00:00:00Z"}`)
		case "POST " + base + "credentials/registry":
			_, _ = io.WriteString(w, `{"registry_host":"example.org","repository":"game","username":"user","password":"pass","pull_secret":"pull"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.RequestURI())
			http.NotFound(w, r)
		}
	}))
	if config, err := env.GetKubeConfigWithEmbeddedCredentials(); err != nil || config != "config" {
		t.Errorf("kubeconfig: %v", err)
	}
	if exec, err := env.GetKubeExecCredential(); err != nil || *exec != `{"kind":"ExecCredential"}` {
		t.Errorf("exec credential: %v", err)
	}
	if aws, err := env.GetAWSCredentials(); err != nil || aws.Version != 1 || aws.AccessKeyID != "key" || aws.SessionToken != "token" {
		t.Errorf("AWS credentials: %v", err)
	}
	if registry, err := env.GetRegistryCredentials(); err != nil || registry.QualifiedRepository() != "example.org/game" || registry.PullSecret != "pull" {
		t.Errorf("registry credentials: %v", err)
	}
}

func TestAdvertisedRegistryNotFoundDoesNotSelectLegacyPush(t *testing.T) {
	const base = "/tenant/v1/lovely-wombats-build-nimbly/"
	env := credentialTestEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case base + "capabilities":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"capabilities":{"tenantRegistryCredentials":["v1"]}}`)
		case base + "credentials/registry":
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	if _, err := env.GetRegistryCredentials(); err == nil || errors.Is(err, ErrRegistryCredentialsNotServed) {
		t.Error("expected a registry failure without legacy fallback")
	}
}
