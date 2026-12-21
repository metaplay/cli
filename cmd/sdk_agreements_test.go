/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/portalapi"
)

func TestAcceptSdkAgreements(t *testing.T) {
	const first = "11111111-1111-4111-8111-111111111111"
	const second = "22222222-2222-4222-8222-222222222222"
	const third = "33333333-3333-4333-8333-333333333333"
	const outstanding = `{"agreements":[
 {"agreementId":"` + first + `","name":"Privacy","version":"3","url":"https://example.com/privacy"},
 {"agreementId":"` + second + `","name":"Terms","version":"4","url":"https://example.com/terms"},
 {"agreementId":"` + third + `","name":"Preview","version":"5","url":"http://example.com/preview"}
 ]}`
	for _, tc := range []struct {
		name              string
		interactive, auto bool
		list, answers     string
		writes            int
		wantErr           bool
	}{
		{"machine", false, false, `{"agreements":[]}`, "", 0, false},
		{"already accepted", true, false, `{"agreements":[]}`, "", 0, false},
		{"no consent", false, false, outstanding, "", 0, true},
		{"auto agree", false, true, outstanding, "", 3, false},
		{"decline", true, false, outstanding, "n", 0, true},
		{"decline second", true, false, outstanding, "yn", 1, true},
		{"agree separately", true, false, outstanding, "yyy", 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gets, puts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				const path = "/api/cli/v1/agreements"
				if r.Method == "GET" && r.RequestURI == path {
					gets.Add(1)
					_, _ = fmt.Fprint(w, tc.list)
					return
				}
				ids := []string{first, second, third}
				i := int(puts.Add(1)) - 1
				if r.Method != "PUT" || i >= len(ids) || r.RequestURI != path+"/"+ids[i] {
					t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
					w.WriteHeader(400)
					return
				}
				_, _ = fmt.Fprintf(w, `{"agreementId":"%s"}`, ids[i])
			}))
			defer server.Close()
			old := common.PortalBaseURL
			defer func() { common.PortalBaseURL = old }()
			common.PortalBaseURL = server.URL
			defer tui.SetInteractiveMode(tui.IsInteractiveMode())
			tui.SetInteractiveMode(tc.interactive)
			client := portalapi.NewClient(&auth.TokenSet{AccessToken: "test-token"})
			prompts := 0
			confirm := func(_ context.Context, q string) (bool, error) {
				expected := [][]string{{"Privacy", "version 3", "https://example.com/privacy"}, {"Terms", "version 4", "https://example.com/terms"}, {"Preview", "version 5", "http://example.com/preview"}}
				if prompts >= len(tc.answers) {
					t.Fatalf("unexpected prompt %q", q)
				}
				for _, part := range expected[prompts] {
					if !strings.Contains(q, part) {
						t.Errorf("missing %q in %q", part, q)
					}
				}
				prompts++
				return tc.answers[prompts-1] == 'y', nil
			}
			const suggestion = "Accept it somehow"
			err := acceptSdkAgreements(t.Context(), client, tc.auto, confirm, suggestion)
			if (err != nil) != tc.wantErr || gets.Load() != 1 || int(puts.Load()) != tc.writes || prompts != len(tc.answers) {
				t.Fatalf("GETs %d PUTs %d prompts %d error %v", gets.Load(), puts.Load(), prompts, err)
			}
			// In non-interactive mode, the error suggests what the caller can do.
			if cliErr, ok := clierrors.AsCLIError(err); err != nil && !tc.interactive && (!ok || cliErr.Suggestion != suggestion) {
				t.Errorf("error %v has no suggestion %q", err, suggestion)
			}
		})
	}
}
