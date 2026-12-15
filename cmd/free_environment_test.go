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

const (
	freeFlags = " --option free --name QA --yes"
	freeOffer = `{"family":"free","optionId":"small-option","availableCount":1,"blockers":[],"waitlistEligible":false}`
	freeQuota = `"quota":{"used":2,"limit":2,"occupants":[{
		"projectId":"other-game","projectUuid":"44444444-4444-4444-8444-444444444444",
		"environmentUuid":"` + newEnv + `","environmentId":"other-game-demo","name":"Demo",
		"state":"sleeping","portalUrl":"https://example.com/demo"}]},"waitlistEligible":false`
)

// Keep a paid option available so a fallback would result in an unexpected request.
func withFreeOption(option string) string {
	overview := strings.Replace(liveOverview, "small-option", "paid-option", 1)
	return strings.TrimSuffix(overview, "}") + `,"freeOption":` + option + "}"
}

func TestCreateFreeEnvironmentFlags(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"create", "env"})
	if err != nil {
		t.Fatal(err)
	}
	// Free is one more option label. Help does not announce it before the portal offers it.
	if cmd.Flags().Lookup("free") != nil || strings.Contains(cmd.Flags().FlagUsages(), "free") {
		t.Error("expected no separate or advertised free flag")
	}
	for _, flags := range []string{createFlags + " --option free", " --option free --name QA", " --option free --yes"} {
		checkCreateFailure(t, runCreateEnvironment(t, createByUUID+flags, 2), "INVALID_ARGUMENT")
	}
	checkCreateFailure(t, runCreateEnvironment(t, createByUUID+freeFlags, 1,
		createExchange{"GET " + statusPath, 200, liveOverview}), "OPTION_UNAVAILABLE")
}

func TestCreateFreeEnvironment(t *testing.T) {
	paid := strings.NewReplacer("paid-option", "small-option", "small-option", "free-id").Replace(withFreeOption(freeOffer))
	for _, tc := range []struct{ name, overview, flags string }{
		{"shortcut", withFreeOption(freeOffer), freeFlags},
		{"advertised ID", withFreeOption(freeOffer), createFlags},
		{"paid alongside free", paid, createFlags},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := runCreateEnvironment(t, createByUUID+tc.flags, 0,
				createExchange{"GET " + statusPath, 200, tc.overview},
				createExchange{"POST " + createPath, 202, acceptedEnv})
			var receipt struct{ Status, EnvironmentUUID, InspectCommand string }
			if json.Unmarshal([]byte(raw), &receipt) != nil || receipt.Status != "accepted" || receipt.EnvironmentUUID != newEnv || receipt.InspectCommand != "metaplay get env "+newEnv {
				t.Fatal(raw)
			}
		})
	}
}

func TestCreateFreeEnvironmentNameConflict(t *testing.T) {
	overview := strings.Replace(withFreeOption(freeOffer), `"Dev"`, `"QA"`, 1)
	raw := runCreateEnvironment(t, createByUUID+freeFlags, 1, createExchange{"GET " + statusPath, 200, overview})
	checkCreateFailure(t, raw, "NAME_CONFLICT")
}

func TestCreateFreeEnvironmentUncertain(t *testing.T) {
	status := createExchange{"GET " + statusPath, 200, withFreeOption(freeOffer)}
	raw := runCreateEnvironment(t, createByUUID+freeFlags, 1, status,
		createExchange{"POST " + createPath, 502, "private-value"}, status)
	details := checkCreateFailure(t, raw, "CREATION_UNCERTAIN")
	if details.Reconciled == nil || !*details.Reconciled {
		t.Fatal(raw)
	}
}

func TestCreateFreeEnvironmentRefusals(t *testing.T) {
	for _, tc := range []struct{ blocker, code, details string }{
		{"user_quota", "FREE_USER_QUOTA", freeQuota},
		{"shared_capacity", "FREE_SHARED_CAPACITY", `"waitlistEligible":true`},
	} {
		blocked := withFreeOption(`{"family":"free","availableCount":0,"blockers":["` + tc.blocker + `"],` + tc.details + `}`)
		refusal := `{"code":"` + tc.code + `","message":"private-value","details":{` + tc.details + `}}`
		for _, stage := range []string{"before", "after"} {
			t.Run(tc.blocker+"/"+stage, func(t *testing.T) {
				exchanges := []createExchange{{"GET " + statusPath, 200, blocked}}
				if stage == "after" {
					exchanges = []createExchange{
						{"GET " + statusPath, 200, withFreeOption(freeOffer)},
						{"POST " + createPath, 409, refusal},
					}
				}
				raw := runCreateEnvironment(t, createByUUID+freeFlags, 1, exchanges...)
				checkCreateFailure(t, raw, tc.code)
				var result struct {
					Error struct {
						Details struct {
							WaitlistEligible bool
							Quota            struct {
								Used, Limit int
								Occupants   []struct{ ProjectID, EnvironmentUUID, InspectCommand, State, PortalURL string }
							}
						}
					}
				}
				if err := json.Unmarshal([]byte(raw), &result); err != nil {
					t.Fatal(err)
				}
				details := result.Error.Details
				if details.WaitlistEligible != (tc.blocker == "shared_capacity") {
					t.Fatal(raw)
				}
				if tc.blocker == "user_quota" {
					q := details.Quota
					if q.Used != 2 || q.Limit != 2 || len(q.Occupants) != 1 {
						t.Fatal(raw)
					}
					row := q.Occupants[0]
					if row.ProjectID != "other-game" || row.EnvironmentUUID != newEnv || row.InspectCommand != "metaplay get env "+newEnv || row.State != "sleeping" || row.PortalURL != "https://example.com/demo" {
						t.Fatal(raw)
					}
				}
			})
		}
	}
}

func TestFreeEnvironmentAvailability(t *testing.T) {
	const args = "env --available --project-uuid " + liveProject
	for _, tc := range []struct {
		name, option string
		want         []string
	}{
		{"available", freeOffer, []string{"free  "}},
		{"quota", `{"family":"free","availableCount":0,"blockers":["user_quota"],` + freeQuota + `}`, []string{"free: you are using 2 of 2 free environments, counted across all your organizations.\n", "        demo (other-game-demo) in project other-game: sleeping\n", "        one more is in a project you cannot access.\n", "        to create another, delete one in the portal first.\n"}},
		{"shared", `{"family":"free","availableCount":0,"blockers":["shared_capacity"],"waitlistEligible":true}`, []string{"shared", "waitlist"}},
		{"verification", `{"family":"free","availableCount":0,"blockers":["verified_email_required"],"waitlistEligible":false}`, []string{"email"}},
		{"role", `{"family":"free","availableCount":0,"blockers":["organization_role_required"],"waitlistEligible":false}`, []string{"organization"}},
		{"temporary", `{"family":"free","availableCount":0,"blockers":["temporarily_unavailable"],"waitlistEligible":false}`, []string{"later"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replies := map[string]commandFixture{statusPath: {200, withFreeOption(tc.option)}}
			out := runEnvironmentCommand(t, args, replies, 0, false)
			for _, fragment := range tc.want {
				if !strings.Contains(strings.ToLower(out), fragment) {
					t.Errorf("missing %q in %s", fragment, out)
				}
			}
			raw := runEnvironmentCommand(t, args+" --format=json", replies, 0, false)
			var result struct{ Options, Blockers []json.RawMessage }
			if err := json.Unmarshal([]byte(raw), &result); err != nil {
				t.Fatal(err)
			}
			rows := result.Blockers
			if tc.name == "available" {
				rows = result.Options
			}
			for _, row := range rows {
				if strings.Contains(strings.ToLower(string(row)), "free") {
					return
				}
			}
			t.Fatalf("missing free option or blocker in %s", raw)
		})
	}
}

func TestFreeClaimRevoked(t *testing.T) {
	raw := runCreateEnvironment(t, createByUUID+freeFlags, 1, createExchange{"GET " + statusPath, 200, withFreeOption(freeOffer)}, createExchange{"POST " + createPath, 409, `{"code":"CREATION_OPTION_UNAVAILABLE","message":"private-value"}`})
	checkCreateFailure(t, raw, "OPTION_UNAVAILABLE")
	if strings.Contains(raw, "waitlist") || strings.Contains(raw, "quota") {
		t.Fatal(raw)
	}
}

func TestFreeClaimMissingOccupantUUID(t *testing.T) {
	refusal := `{"code":"FREE_USER_QUOTA","message":"private-value","details":{` + strings.Replace(freeQuota, `"environmentUuid":"`+newEnv+`",`, "", 1) + `}}`
	raw := runCreateEnvironment(t, createByUUID+freeFlags, 1, createExchange{"GET " + statusPath, 200, withFreeOption(freeOffer)}, createExchange{"POST " + createPath, 409, refusal})
	checkCreateFailure(t, raw, "FREE_USER_QUOTA")
	if strings.Contains(raw, "inspectCommand") || strings.Contains(raw, "other-game") {
		t.Fatal(raw)
	}
}

func TestFreeOfferAccountRestrictions(t *testing.T) {
	status := withFreeOption(`{"family":"free","availableCount":0,"blockers":["verified_email_required","user_quota","shared_capacity"],` + freeQuota + `}`)
	raw := runCreateEnvironment(t, createByUUID+freeFlags, 1, createExchange{"GET " + statusPath, 200, status})
	checkCreateFailure(t, raw, "FREE_VERIFICATION_REQUIRED")
	if !strings.Contains(raw, "other-game") || !strings.Contains(raw, "/user") || strings.Contains(raw, "waitlist") {
		t.Fatal(raw)
	}
}

func TestPaidSelectionOmitsFreeQuota(t *testing.T) {
	var status portalapi.GetProjectEnvironmentStatusResponse
	if err := json.Unmarshal([]byte(withFreeOption(`{"family":"free","availableCount":0,"blockers":["user_quota"],`+freeQuota+`}`)), &status); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	_, _, err := readEnvironmentCreation(strings.NewReader("yes\n"), &out, nil, &status, "", "paid-option", "QA", false, true)
	if err != nil || strings.Contains(out.String(), "other-game") || strings.Contains(out.String(), "quota") {
		t.Fatal(err, out.String())
	}
}

func TestFreeEnvironmentPicker(t *testing.T) {
	var status portalapi.GetProjectEnvironmentStatusResponse
	if err := json.Unmarshal([]byte(withFreeOption(freeOffer)), &status); err != nil {
		t.Fatal(err)
	}
	for _, confirm := range []string{"yes", "no"} {
		var out strings.Builder
		var shown []string
		// Free is the second item of the dialog, after the paid option.
		option, name, err := readEnvironmentCreation(strings.NewReader("QA\n"+confirm+"\n"), &out, fakeOptionPicker(1, &shown), &status, "", "", "", false, true)
		if len(shown) != 3 || shown[2] != "free (1 available)" || !strings.Contains(out.String(), `Create "QA" (free) in blue-game? [y/N]`) {
			t.Fatal(shown, out.String())
		}
		if confirm == "no" {
			requireCreationChoiceError(t, err, "CANCELLED")
			continue
		}
		if err != nil || option.Family != "free" || name != "QA" {
			t.Fatal(err, name, option)
		}
	}
}

func TestFreeProvisioningOutcomes(t *testing.T) {
	for _, tc := range []struct{ code, expected, hint string }{
		{"FREE_PROVISIONING_REFUSED", "FREE_PROVISIONING_REFUSED", "available again"},
		{"FREE_PROVISIONING_UNCERTAIN", "CREATION_UNCERTAIN", "free quota stays in use"},
	} {
		status := createExchange{"GET " + statusPath, 200, withFreeOption(freeOffer)}
		replies := []createExchange{{"GET /api/cli/v1/projects", 200, projectList}, status, {"POST " + createPath, 502, `{"code":"` + tc.code + `","message":"private-value"}`}}
		if tc.expected == "CREATION_UNCERTAIN" {
			replies = append(replies, status)
		}
		raw := runCreateEnvironment(t, "env --project "+createCheckout(t)+freeFlags, 1, replies...)
		checkCreateFailure(t, raw, tc.expected)
		if !strings.Contains(raw, tc.hint) {
			t.Fatal(raw)
		}
	}
}
