/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"encoding/json"
	"slices"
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
			// JSON carries the exact identifiers. People read names, IDs and a command they can type.
			for _, value := range []string{"game-demo", project, env, "Demo", "tearing_down", "https://example.com/demo", "metaplay get env " + env} {
				if !strings.Contains(string(raw), value) {
					t.Errorf("missing %q in JSON %s", value, raw)
				}
			}
			// People read the limit once, then what counts toward it, then what to do.
			if out.usage() != "You are using 3 of 4 free environments, counted across all your organizations." {
				t.Error(out.usage())
			}
			if counted := out.counted(); !slices.Equal(counted, []string{"Demo (game-demo) in project game: deleting", "2 more are in projects you cannot access."}) {
				t.Errorf("counted %q", counted)
			}
			if out.nextStep() != "One is being deleted. Try again once that finishes, or delete another in the portal." {
				t.Error(out.nextStep())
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
	if err != nil || string(raw) != `{"used":1,"limit":1,"occupants":[]}` ||
		!slices.Equal(out.counted(), []string{"It is in a project you cannot access."}) || !strings.Contains(out.nextStep(), "Contact support") {
		t.Fatalf("unexpected hidden quota %s, %v", raw, err)
	}
	status.FreeOption.Quota.Used = 0
	if len(freeOfferQuota(&status).counted()) != 0 {
		t.Fatal("unused quota should have no hidden occupants")
	}
	// The usual case: one visible environment that can be deleted, or one already on its way out.
	one := newEnvironmentQuota(1, 1)
	one.add("game", "", "game-demo", "", "Demo", "sleeping", "")
	if !slices.Equal(one.counted(), []string{"Demo (game-demo) in project game: sleeping"}) || one.nextStep() != "To create another, delete one in the portal first." {
		t.Fatal(one.counted(), one.nextStep())
	}
	one.Occupants[0].State = "tearing_down"
	if one.nextStep() != "It is being deleted. Try again once that finishes." {
		t.Fatal(one.nextStep())
	}
}

// A reached limit is shown beside a blocker that comes first, so that
// fixing the first is not followed by a surprise.
func TestFreeQuotaBesideAnotherBlocker(t *testing.T) {
	full := newEnvironmentQuota(1, 1)
	full.add("game", "", "game-demo", "", "Demo", "sleeping", "")
	failure := freeCreationFailure("FREE_VERIFICATION_REQUIRED", full, false)
	want := []string{"You are also using 1 of 1 free environments, counted across all your organizations.", "Demo (game-demo) in project game: sleeping"}
	if !slices.Equal(failure.labels, want) || !strings.Contains(failure.Message, "verified email") {
		t.Fatalf("labels %q, message %q", failure.labels, failure.Message)
	}
	if spare := freeCreationFailure("FREE_VERIFICATION_REQUIRED", newEnvironmentQuota(0, 1), false); len(spare.labels) != 0 {
		t.Fatalf("an unused limit needs no remark: %q", spare.labels)
	}
}
