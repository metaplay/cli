/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package envapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTenantVersionSelection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		v1, fail bool
	}{
		{"before discovery", 404, "", false, false},
		{"older discovery", 200, `{"capabilities":{"another":["v1"]}}`, false, false},
		{"alpha", 200, `{"capabilities":{"op":["alpha"]}}`, false, false},
		{"prefer supported", 200, `{"capabilities":{"op":["alpha","v2","v1"]}}`, true, false},
		{"future only", 200, `{"capabilities":{"op":["v2"]}}`, false, true},
		{"null versions", 200, `{"capabilities":{"op":null}}`, false, true},
		{"null", 200, "null", false, true},
		{"malformed", 200, "{", false, true},
		{"denied", 403, "", false, true},
		{"unavailable", 503, "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/prefix/tenant/v1/test-env/capabilities" || r.Header.Get("Authorization") != "Bearer test-token" {
					t.Errorf("unexpected discovery request %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			env := newTestTargetEnvironment(server.URL + "/prefix")
			env.StackApiClient.Resty.SetRetryCount(0)
			v1, err := env.useTenantV1(t.Context(), "op")
			if v1 != tc.v1 || (err != nil) != tc.fail {
				t.Fatalf("v1=%v, error=%v", v1, err)
			}
		})
	}
}
