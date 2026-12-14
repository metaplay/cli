/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/common"
)

func TestInitProjectLocalSdkAgreements(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	const agreements = "GET /api/cli/v1/agreements"
	const accept = "PUT /api/cli/v1/agreements/" + id
	const projects = "GET /api/cli/v1/projects"
	const environments = "GET /api/cli/v1/projects/blue-game/environments"

	expires := time.Now().Add(time.Hour)
	logIn(t, useAuthProvider(t, expires), expires)
	defer tui.SetInteractiveMode(tui.IsInteractiveMode())
	tui.SetInteractiveMode(false)

	for _, tc := range []struct {
		name    string
		auto    bool
		want    []string
		wantErr string
	}{
		{"yes alone", false, []string{agreements}, "Agreement to Terms"},
		{"explicit auto-agree", true, []string{agreements, accept, projects, environments}, "invalid Metaplay SDK archive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				request := r.Method + " " + r.RequestURI
				got = append(got, request)
				switch request {
				case agreements:
					_, _ = fmt.Fprint(w, `{"agreements":[{"agreementId":"`+id+`","name":"Terms","version":"2","url":"https://example.com/terms"}]}`)
				case accept:
					_, _ = fmt.Fprint(w, `{"agreementId":"`+id+`"}`)
				case projects:
					_, _ = fmt.Fprint(w, `{"organizations":[{"name":"Games","role":"admin","projects":[{"projectId":"blue-game","name":"Blue","tier":"pre-launch"}]}]}`)
				case environments:
					_, _ = fmt.Fprint(w, `{"environments":[]}`)
				default:
					http.NotFound(w, r)
				}
			}))
			previous := common.PortalBaseURL
			defer func() { common.PortalBaseURL = previous }()
			common.PortalBaseURL = server.URL

			// Stop at local archive validation before any project files are written.
			root := t.TempDir()
			opts := initProjectOpts{
				projectPath:            root,
				absoluteProjectPath:    root,
				flagProjectID:          "blue-game",
				flagSdkSource:          filepath.Join(root, "missing.zip"),
				flagAutoConfirm:        true,
				flagAutoAgreeContracts: tc.auto,
			}
			cmd := &cobra.Command{}
			cmd.SetContext(t.Context())
			err := opts.Run(cmd)
			server.Close()
			if !slices.Equal(got, tc.want) || err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("requests %v, error %v, want %v and error containing %q", got, err, tc.want, tc.wantErr)
			}
		})
	}
}
