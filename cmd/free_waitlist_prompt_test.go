/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/portalapi"
)

func TestOfferFreeWaitlist(t *testing.T) {
	joined := []string{"joined", "No environment was created", "--leave"}
	for _, tc := range []struct {
		name, input    string
		lookup, signup commandFixture
		want           []string
	}{
		{"member", "yes\n", commandFixture{200, waitlistJoined}, commandFixture{}, []string{"--leave"}},
		{"decline", "no\n", commandFixture{200, waitlistAbsent}, commandFixture{}, nil},
		{"default", "\n", commandFixture{200, waitlistAbsent}, commandFixture{}, nil},
		{"EOF", "", commandFixture{200, waitlistAbsent}, commandFixture{}, nil},
		{"invalid", "yesterday\n", commandFixture{200, waitlistAbsent}, commandFixture{}, nil},
		{"short yes", "y\n", commandFixture{200, waitlistAbsent}, commandFixture{200, waitlistJoined}, joined},
		{"yes", "yes\n", commandFixture{200, waitlistAbsent}, commandFixture{200, waitlistJoined}, joined},
		{"capacity returned", "yes\n", commandFixture{200, waitlistAbsent}, commandFixture{409, `{"code":"FREE_CAPACITY_AVAILABLE","message":"private-value"}`}, []string{"available"}},
		{"signup unavailable", "yes\n", commandFixture{200, waitlistAbsent}, commandFixture{503, `{"code":"FREE_TEMPORARILY_UNAVAILABLE","message":"private-value"}`}, []string{"later"}},
		{"lookup failed", "yes\n", commandFixture{503, "private-value"}, commandFixture{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				index := calls.Add(1)
				reply, method, wantBody := tc.lookup, http.MethodGet, ""
				if index == 2 {
					reply, method, wantBody = tc.signup, http.MethodPut, `{"projectUuid":"`+liveProject+`"}`
				}
				body, err := io.ReadAll(r.Body)
				if index > 2 || reply.status == 0 || r.Method != method || r.RequestURI != "/api/cli/v1/free-environment-waitlist" || r.Header.Get("Authorization") != "Bearer test-token" || err != nil || string(body) != wantBody {
					t.Errorf("unexpected request %d: %s %s %s", index, r.Method, r.RequestURI, body)
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(reply.status)
				_, _ = io.WriteString(w, reply.body)
			}))
			defer server.Close()
			old := common.PortalBaseURL
			t.Cleanup(func() { common.PortalBaseURL = old })
			common.PortalBaseURL = server.URL
			client := portalapi.NewClient(&auth.TokenSet{AccessToken: "test-token"})
			failure := freeCreationFailure("FREE_SHARED_CAPACITY", nil, true)
			failure.Details.ProjectUUID = liveProject
			var out strings.Builder
			in := strings.NewReader(tc.input)
			got := offerFreeWaitlist(t.Context(), client, failure, in, &out)
			wantCalls := int32(1)
			if tc.signup.status != 0 {
				wantCalls++
			}
			if calls.Load() != wantCalls {
				t.Errorf("got %d requests, want %d", calls.Load(), wantCalls)
			}
			if tc.lookup.body == waitlistAbsent {
				if !strings.Contains(strings.ToLower(out.String()), "[y/n]") {
					t.Errorf("missing confirmation: %s", out.String())
				}
			} else if in.Len() != len(tc.input) {
				t.Error("read confirmation without establishing absence")
			}
			if got.Code != "FREE_SHARED_CAPACITY" || clierrors.GetExitCode(writeEnvironmentFailure(&cobra.Command{}, "text", got, false)) != 1 {
				t.Errorf("lost original creation failure: %+v", got)
			}
			if strings.Contains(out.String()+got.NextStep+got.Message, "private-value") {
				t.Error("exposed raw response")
			}
			for _, want := range tc.want {
				if !strings.Contains(got.NextStep, want) {
					t.Errorf("missing %q in %q", want, got.NextStep)
				}
			}
		})
	}
}

func TestSkipFreeWaitlist(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.NotFound(w, r)
	}))
	defer server.Close()
	old := common.PortalBaseURL
	t.Cleanup(func() { common.PortalBaseURL = old })
	common.PortalBaseURL = server.URL
	client := portalapi.NewClient(&auth.TokenSet{AccessToken: "test-token"})
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		ctx      context.Context
		code     string
		eligible bool
	}{
		{t.Context(), "FREE_USER_QUOTA", false},
		{t.Context(), "FREE_SHARED_CAPACITY", false},
		{canceled, "FREE_SHARED_CAPACITY", true},
	} {
		failure := freeCreationFailure(tc.code, nil, tc.eligible)
		failure.Details.ProjectUUID = liveProject
		var out strings.Builder
		in := strings.NewReader("yes\n")
		got := offerFreeWaitlist(tc.ctx, client, failure, in, &out)
		if got.Code != tc.code || out.Len() != 0 || in.Len() != 4 || calls.Load() != 0 {
			t.Errorf("unexpected offer for %s: %s (%d calls)", tc.code, out.String(), calls.Load())
		}
	}
}
