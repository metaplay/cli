/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/metaplay/cli/pkg/portalapi"
)

func TestFreeQuotaOutput(t *testing.T) {
	const project = "11111111-1111-4111-8111-111111111111"
	const env = "22222222-2222-4222-8222-222222222222"
	const quota = `{"used":3,"limit":4,"occupants":[{
		"projectId":"game","projectUuid":"` + project + `","environmentId":"game-demo",
		"environmentUuid":"` + env + `","name":"Demo","state":"tearing_down",
		"portalUrl":"https://example.com/demo","organizationName":"unknown"}]}`
	var status portalapi.GetProjectEnvironmentStatusResponse
	var refusal portalapi.CLIAPIError
	if err := json.Unmarshal([]byte(`{"freeOption":{"quota":`+quota+`}}`), &status); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"details":{"quota":`+quota+`}}`), &refusal); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]*environmentQuotaOutput{"offer": freeOfferQuota(&status), "refusal": freeRefusalQuota(&refusal)} {
		t.Run(name, func(t *testing.T) {
			if out == nil || out.Used != 3 || out.Limit != 4 || len(out.Occupants) != 1 {
				t.Fatalf("unexpected quota %+v", out)
			}
			raw, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "unknown") {
				t.Errorf("unexpected organization in %s", raw)
			}
			diagnostic := out.text()
			for _, value := range []string{"game-demo", project, env, "Demo", "tearing_down", "https://example.com/demo", "metaplay get env " + env} {
				if !strings.Contains(string(raw), value) || !strings.Contains(diagnostic, value) {
					t.Errorf("missing %q in JSON %s or text %s", value, raw, diagnostic)
				}
			}
			for _, value := range []string{"3/4", "across all organizations", "Sleeping", "pending deletion", "hidden"} {
				if !strings.Contains(diagnostic, value) {
					t.Errorf("missing %q in %s", value, diagnostic)
				}
			}
		})
	}
}

func TestFreeQuotaVisibility(t *testing.T) {
	var status portalapi.GetProjectEnvironmentStatusResponse
	var refusal portalapi.CLIAPIError
	if freeOfferQuota(&status) != nil || freeRefusalQuota(&refusal) != nil {
		t.Fatal("missing quota should stay absent")
	}
	if err := json.Unmarshal([]byte(`{"freeOption":{"quota":{"used":1,"limit":1,"occupants":[]}}}`), &status); err != nil {
		t.Fatal(err)
	}
	out := freeOfferQuota(&status)
	raw, err := json.Marshal(out)
	if err != nil || string(raw) != `{"used":1,"limit":1,"occupants":[]}` || !strings.Contains(out.text(), "hidden") {
		t.Fatalf("unexpected hidden quota %s, %v", raw, err)
	}
	status.FreeOption.Quota.Used = 0
	if strings.Contains(freeOfferQuota(&status).text(), "hidden") {
		t.Fatal("unused quota should have no hidden occupants")
	}
}
