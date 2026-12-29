/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package environmentconfigs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file as the Unity editor writes it: an offline entry, an old-format entry for an environment, and a game
// field ahead of the Metaplay ones, as Release 34 to 38 write them.
const sampleFile = `[
  {
    "MyExtendedInt": 7,
    "Version": 1,
    "Id": "offline",
    "DisplayName": "",
    "Description": "",
    "ConnectionEndpointConfig": {
      "ServerHost": "",
      "ServerPort": 0,
      "ServerPortForWebSocket": 0,
      "EnableTls": false,
      "CdnBaseUrl": "",
      "PublicWebApiUrl": "",
      "BackupGateways": [],
      "IsOfflineMode": true
    },
    "ClientLoggingConfig": {
      "LogLevel": "Debug",
      "LogLevelOverrides": []
    },
    "GameConfigMutationDetection": {
      "Enabled": true,
      "CheckIntervalSeconds": 30.0
    }
  },
  {
    "MyExtendedInt": 3,
    "Version": 1,
    "Id": "Development",
    "DisplayName": "",
    "Description": "Shared dev <server> & friends",
    "ConnectionEndpointConfig": {
      "ServerHost": "tough-falcons.p1.example",
      "ServerPort": 9339,
      "ServerPortForWebSocket": 9380,
      "EnableTls": true,
      "CdnBaseUrl": "https://old-assets/",
      "PublicWebApiUrl": "",
      "BackupGateways": [],
      "IsOfflineMode": false
    },
    "ClientLoggingConfig": {
      "LogLevel": "Warning",
      "LogLevelOverrides": [
        {
          "ChannelName": "Net",
          "LogLevel": "Verbose"
        }
      ]
    },
    "ClientGameConfigBuildApiConfig": {
      "AdminApiBaseUrl": "https://old-admin/api/",
      "AdminApiAuthenticationTokenProvider": "OAuth2",
      "AdminApiCredentialsPath": "",
      "AdminApiOAuth2Settings": {
        "ClientId": "old",
        "ClientSecret": "old",
        "AuthorizationEndpoint": "https://auth.metaplay.dev/oauth2/auth",
        "TokenEndpoint": "https://auth.metaplay.dev/oauth2/token",
        "Audience": "old",
        "LocalCallbackUrls": [],
        "UseStateParameter": true
      }
    }
  }
]`

// The format of the newest SDK release.
var current, _ = FormatForSDK(40)

func environment(humanID string) Environment {
	return Environment{
		HumanID:         humanID,
		DisplayName:     "Dev " + humanID,
		ServerHost:      humanID + ".p1.example",
		ServerPorts:     []int{9339, 9340},
		WebSocketPorts:  []int{9380},
		TLS:             true,
		CdnBaseURL:      "https://" + humanID + "-assets.p1.example/",
		PublicWebAPIURL: "https://" + humanID + "-public.p1.example/",
		AdminAPIBaseURL: "https://" + humanID + "-admin.p1.example/api/",
		OAuth2: OAuth2{
			ClientID:              humanID,
			ClientSecret:          "secret&<x>",
			Audience:              humanID,
			AuthorizationEndpoint: "https://auth.metaplay.dev/oauth2/auth",
			TokenEndpoint:         "https://auth.metaplay.dev/oauth2/token",
			LocalCallback:         "http://localhost:42543/oauth2/",
			UseStateParameter:     true,
		},
	}
}

func decode(t *testing.T, file []byte) []map[string]any {
	t.Helper()
	var entries []map[string]any
	if err := json.Unmarshal(file, &entries); err != nil {
		t.Fatalf("output is not a JSON array of objects: %v\n%s", err, file)
	}
	return entries
}

func TestMigratesOldFormatEntryAndKeepsEverythingElse(t *testing.T) {
	out, changes, err := Apply([]byte(sampleFile), []Environment{environment("tough-falcons")}, current)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Outcome != Migrated || changes[0].PreviousID != "Development" {
		t.Fatalf("unexpected changes %+v", changes)
	}

	// The untouched entry keeps its exact bytes, including the float formatting.
	offline := sampleFile[strings.Index(sampleFile, "  {"):strings.Index(sampleFile, "  },")]
	if !strings.Contains(string(out), offline) {
		t.Fatalf("offline entry changed:\n%s", out)
	}
	if strings.Contains(string(out), `\u003c`) || !strings.Contains(string(out), `"secret&<x>"`) {
		t.Fatalf("expected no HTML escaping:\n%s", out)
	}
	if strings.HasSuffix(string(out), "\n") {
		t.Fatal("expected no final newline, as the original had none")
	}

	entries := decode(t, out)
	migrated := entries[1]
	if migrated["Version"] != float64(2) || migrated["Id"] != "tough-falcons" || migrated["DisplayName"] != "Dev tough-falcons" {
		t.Fatalf("unexpected identity %+v", migrated)
	}
	if migrated["MyExtendedInt"] != float64(3) || migrated["Description"] != "Shared dev <server> & friends" {
		t.Fatalf("lost the entry's own fields %+v", migrated)
	}
	if logging := migrated["ClientLoggingConfig"].(map[string]any); logging["LogLevel"] != "Warning" {
		t.Fatalf("expected the developer's logging config to be kept, got %+v", logging)
	}
	connection := migrated["ConnectionEndpointConfig"].(map[string]any)
	if connection["ServerHost"] != "tough-falcons.p1.example" || connection["ServerPort"] != float64(9339) ||
		connection["CdnBaseUrl"] != "https://tough-falcons-assets.p1.example/" || connection["PublicWebApiUrl"] != "https://tough-falcons-public.p1.example/" {
		t.Fatalf("unexpected connection %+v", connection)
	}
	backups := connection["BackupGateways"].([]any)
	if len(backups) != 1 || backups[0].(map[string]any)["ServerPort"] != float64(9340) {
		t.Fatalf("expected the second port as a backup gateway, got %+v", backups)
	}
	settings := migrated["ClientGameConfigBuildApiConfig"].(map[string]any)["AdminApiOAuth2Settings"].(map[string]any)
	if settings["ClientId"] != "tough-falcons" || settings["LocalCallbackUrls"].([]any)[0] != "http://localhost:42543/oauth2/" {
		t.Fatalf("unexpected OAuth2 settings %+v", settings)
	}

	// The key order is kept: the game field first, then the Metaplay ones.
	if !strings.Contains(string(out), "\"MyExtendedInt\": 3,\n    \"Version\": 2,\n    \"Id\": \"tough-falcons\"") {
		t.Fatalf("key order changed:\n%s", out)
	}
}

func TestSecondRunChangesNothing(t *testing.T) {
	envs := []Environment{environment("tough-falcons"), environment("new-env")}
	first, _, err := Apply([]byte(sampleFile), envs, current)
	if err != nil {
		t.Fatal(err)
	}
	second, changes, err := Apply(first, envs, current)
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != string(first) {
		t.Fatal("second run changed the file")
	}
	for _, change := range changes {
		if change.Outcome != Unchanged {
			t.Fatalf("expected no change on the second run, got %+v", changes)
		}
	}
}

func TestUnchangedFileIsReturnedAsIs(t *testing.T) {
	// Formatting the Unity editor would not produce must survive when there is nothing to do.
	file := []byte("[ {\"Id\": \"offline\"} ]\r\n")
	out, changes, err := Apply(file, nil, current)
	if err != nil || string(out) != string(file) || len(changes) != 0 {
		t.Fatalf("expected the input back, got %q, %+v, %v", out, changes, err)
	}
}

func TestAddsNewEntryAtTheEnd(t *testing.T) {
	out, changes, err := Apply([]byte(sampleFile+"\n"), []Environment{environment("new-env")}, current)
	if err != nil {
		t.Fatal(err)
	}
	if changes[0].Outcome != Added {
		t.Fatalf("unexpected changes %+v", changes)
	}
	if !strings.HasSuffix(string(out), "]\n") {
		t.Fatal("expected the final newline to be kept")
	}
	entries := decode(t, out)
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}
	added := entries[2]
	if added["Version"] != float64(2) || added["Id"] != "new-env" || added["Description"] != nil {
		t.Fatalf("unexpected new entry %+v", added)
	}
	if _, ok := added["MyExtendedInt"]; ok {
		t.Fatal("a new entry must leave the game's fields to the SDK's defaults")
	}
	if added["ClientLoggingConfig"].(map[string]any)["LogLevel"] != "Debug" {
		t.Fatal("expected the editor's default logging config on a new entry")
	}
}

func TestUpdatesEntryByHumanID(t *testing.T) {
	migrated, _, err := Apply([]byte(sampleFile), []Environment{environment("tough-falcons")}, current)
	if err != nil {
		t.Fatal(err)
	}
	moved := environment("tough-falcons")
	moved.DisplayName = "Renamed"
	moved.AdminAPIBaseURL = "https://moved/api/"
	out, changes, err := Apply(migrated, []Environment{moved}, current)
	if err != nil {
		t.Fatal(err)
	}
	if changes[0].Outcome != Updated {
		t.Fatalf("unexpected changes %+v", changes)
	}
	entry := decode(t, out)[1]
	if entry["DisplayName"] != "Renamed" || entry["ClientGameConfigBuildApiConfig"].(map[string]any)["AdminApiBaseUrl"] != "https://moved/api/" {
		t.Fatalf("expected the entry to be updated, got %+v", entry)
	}
}

func TestConflictLeavesBothEntriesAlone(t *testing.T) {
	// An entry with the human ID already exists alongside the old-format one for the same host.
	file := strings.Replace(sampleFile, "\n]", `,
  {
    "Version": 2,
    "Id": "tough-falcons",
    "DisplayName": "Other"
  }
]`, 1)
	out, changes, err := Apply([]byte(file), []Environment{environment("tough-falcons")}, current)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Outcome != Conflict || changes[0].PreviousID != "Development" || changes[0].ConflictingID != "tough-falcons" {
		t.Fatalf("unexpected changes %+v", changes)
	}
	if string(out) != file {
		t.Fatal("a conflict must not change the file")
	}
}

func TestTwoOldFormatEntriesForOneHostAreAConflict(t *testing.T) {
	// Migrating the first would leave the second behind, and every later run would then report a conflict.
	file := `[{"Id":"first","ConnectionEndpointConfig":{"ServerHost":"tough-falcons.p1.example"}},` +
		`{"Id":"second","ConnectionEndpointConfig":{"ServerHost":"tough-falcons.p1.example"}}]`
	out, changes, err := Apply([]byte(file), []Environment{environment("tough-falcons")}, current)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Outcome != Conflict || changes[0].PreviousID != "first" || changes[0].ConflictingID != "second" {
		t.Fatalf("unexpected changes %+v", changes)
	}
	if string(out) != file {
		t.Fatal("a conflict must not change the file")
	}
}

func TestOldFormatEntryWithTheHumanIDIsUpdatedNotRenamed(t *testing.T) {
	file := `[{"Id":"tough-falcons","ConnectionEndpointConfig":{"ServerHost":"tough-falcons.p1.example"}}]`
	_, changes, err := Apply([]byte(file), []Environment{environment("tough-falcons")}, current)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Outcome != Updated || changes[0].PreviousID != "" {
		t.Fatalf("unexpected changes %+v", changes)
	}
}

func TestEntriesNotNamedAreNeverRemoved(t *testing.T) {
	// An environment the caller cannot see is absent from the input, and its entry must survive.
	out, _, err := Apply([]byte(sampleFile), []Environment{environment("new-env")}, current)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, entry := range decode(t, out) {
		ids = append(ids, entry["Id"].(string))
	}
	if strings.Join(ids, ",") != "offline,Development,new-env" {
		t.Fatalf("unexpected entries %v", ids)
	}
}

func TestRejectsFileThatIsNotAnArrayOfObjects(t *testing.T) {
	for _, file := range []string{`{}`, `[1]`, `not json`, `[{"Id": "x"} {}]`, `null`} {
		if _, _, err := Apply([]byte(file), []Environment{environment("x")}, current); err == nil {
			t.Errorf("expected %q to be rejected", file)
		}
	}
}

func TestValidate(t *testing.T) {
	if err := environment("ok").Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Environment){
		"no ports":       func(e *Environment) { e.ServerPorts = nil },
		"bad port":       func(e *Environment) { e.ServerPorts = []int{70000} },
		"no secret":      func(e *Environment) { e.OAuth2.ClientSecret = "" },
		"blank callback": func(e *Environment) { e.OAuth2.LocalCallback = " " },
		"no host":        func(e *Environment) { e.ServerHost = "" },
	} {
		env := environment("x")
		mutate(&env)
		if env.Validate() == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestMigratesVersionWrittenAsString(t *testing.T) {
	file := `[{"Version":"1","Id":"old","ConnectionEndpointConfig":{"ServerHost":"tough-falcons.p1.example"}}]`
	_, changes, err := Apply([]byte(file), []Environment{environment("tough-falcons")}, current)
	if err != nil {
		t.Fatal(err)
	}
	if changes[0].Outcome != Migrated {
		t.Fatalf("outcome = %v", changes[0].Outcome)
	}
}

func TestMigratedEntryWithoutVersionGetsItBeforeID(t *testing.T) {
	file := `[{"MyExtendedInt":3,"Id":"old","DisplayName":"Old","ConnectionEndpointConfig":{"ServerHost":"tough-falcons.p1.example"}}]`
	out, _, err := Apply([]byte(file), []Environment{environment("tough-falcons")}, current)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "\"MyExtendedInt\": 3,\n    \"Version\": 2,\n    \"Id\": \"tough-falcons\",\n    \"DisplayName\"") {
		t.Fatalf("expected Version right before Id:\n%s", out)
	}
}

func TestRefusesInvalidEnvironment(t *testing.T) {
	env := environment("tough-falcons")
	env.ServerPorts = nil
	if _, _, err := Apply([]byte("[]"), []Environment{env}, current); err == nil {
		t.Fatal("expected an error for an environment without ports")
	}
}

func testdata(t *testing.T, name string) []byte {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return contents
}

func formatFor(t *testing.T, release int) Format {
	t.Helper()
	format, ok := FormatForSDK(release)
	if !ok {
		t.Fatalf("no format for release %d", release)
	}
	return format
}

// The expected files were written by each SDK release's own editor code, from the same environments.
func TestWritesWhatEachSDKReleaseWrites(t *testing.T) {
	production := environment("new-env")
	production.Type = "production"
	development := environment("tough-falcons")
	development.Type = "development"

	for _, test := range []struct {
		name         string
		release      int
		before       []byte
		environments []Environment
		want         string
	}{
		// \todo legacy-sdk-32-33: remove this case and testdata/release33-*.json.
		// Release 33 finds the entry by the environment's name and keeps its own Id, description and
		// DoNotBuildForDevices. Its editor writes null for PublicWebApiUrl, where the command writes the URL.
		{"release 33", 33, testdata(t, "release33-before.json"), []Environment{development, production}, "release33-after.json"},
		{"release 37, new entry", 37, []byte("[]"), []Environment{production}, "release37-new-entry.json"},
		{"release 38, new entry", 38, []byte("[]"), []Environment{production}, "release38-new-entry.json"},
		{"newest release, new entry", 40, []byte("[]"), []Environment{production}, "release38-new-entry.json"},
	} {
		t.Run(test.name, func(t *testing.T) {
			out, _, err := Apply(test.before, test.environments, formatFor(t, test.release))
			if err != nil {
				t.Fatal(err)
			}
			if want := testdata(t, test.want); string(out) != string(want) {
				t.Fatalf("got:\n%s\nwant:\n%s", out, want)
			}
			again, changes, err := Apply(out, test.environments, formatFor(t, test.release))
			if err != nil {
				t.Fatal(err)
			}
			for _, change := range changes {
				if change.Outcome != Unchanged {
					t.Fatalf("second run changed %+v", change)
				}
			}
			if string(again) != string(out) {
				t.Fatal("second run changed the file")
			}
		})
	}
}

// \todo legacy-sdk-32-33: remove this test.
func TestRelease32LeavesTheDisplayNameAlone(t *testing.T) {
	out, _, err := Apply(testdata(t, "release33-before.json"), []Environment{environment("tough-falcons")}, formatFor(t, 32))
	if err != nil {
		t.Fatal(err)
	}
	if name := decode(t, out)[0]["DisplayName"]; name != nil {
		t.Fatalf("DisplayName = %v", name)
	}
}

// \todo legacy-sdk-32-33: this becomes Release 34.
func TestNoFormatBeforeRelease32(t *testing.T) {
	if _, ok := FormatForSDK(31); ok {
		t.Fatal("expected no format for release 31")
	}
}

func TestTwoEntriesWithTheHumanIDAreAConflict(t *testing.T) {
	file := `[
  {"Version": 2, "Id": "tough-falcons", "DisplayName": "First"},
  {"Version": 2, "Id": "tough-falcons", "DisplayName": "Second"}
]`
	out, changes, err := Apply([]byte(file), []Environment{environment("tough-falcons")}, current)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Outcome != Conflict || changes[0].PreviousID != "tough-falcons" || changes[0].ConflictingID != "tough-falcons" {
		t.Fatalf("unexpected changes %+v", changes)
	}
	if string(out) != file {
		t.Fatal("a conflict must not change the file")
	}
}

// \todo legacy-sdk-32-33: remove this test.
func TestRelease33LeavesEnvironmentsThatShareANameAlone(t *testing.T) {
	first, second, third := environment("tough-falcons"), environment("brave-otters"), environment("calm-herons")
	second.DisplayName = first.DisplayName
	out, changes, err := Apply([]byte("[]"), []Environment{first, second, third}, formatFor(t, 33))
	if err != nil {
		t.Fatal(err)
	}
	if changes[0].Outcome != SharedName || changes[1].Outcome != SharedName || changes[2].Outcome != Added {
		t.Fatalf("unexpected changes %+v", changes)
	}
	if entries := decode(t, out); len(entries) != 1 || entries[0]["Id"] != third.DisplayName {
		t.Fatalf("entries = %v", entries)
	}
}

func TestRelease33LeavesAnEntryAloneWhenAnEnvironmentWithoutAConfigSharesItsName(t *testing.T) {
	mine := environment("tough-falcons")
	file := `[{"Id":"` + mine.DisplayName + `","ConnectionEndpointConfig":{"ServerHost":"another.p1.example"}}]`
	format := formatFor(t, 33).WithOtherEnvironmentNames([]string{mine.DisplayName})
	out, changes, err := Apply([]byte(file), []Environment{mine}, format)
	if err != nil {
		t.Fatal(err)
	}
	if changes[0].Outcome != SharedName || string(out) != file {
		t.Fatalf("expected the entry to be left alone, got %+v:\n%s", changes, out)
	}
}

// backupGatewaysJSON returns the compact JSON of the first entry's BackupGateways.
func backupGatewaysJSON(t *testing.T, file []byte) string {
	t.Helper()
	var entries []struct{ ConnectionEndpointConfig connectionEndpoint }
	if err := json.Unmarshal(file, &entries); err != nil {
		t.Fatal(err)
	}
	return string(mustMarshal(entries[0].ConnectionEndpointConfig.BackupGateways))
}

func TestKeepsBackupGatewaysOnOtherHosts(t *testing.T) {
	const (
		own      = `{"Id":"","ServerHost":"tough-falcons.p1.example","ServerPort":9340}`
		own2     = `{"Id":"","ServerHost":"tough-falcons.p1.example","ServerPort":9341}`
		stale    = `{"Id":"","ServerHost":"Tough-Falcons.P1.example","ServerPort":9999}`
		other    = `{"Id":"alt","ServerHost":"tough-falcons.other.example","ServerPort":9339}`
		another  = `{"Id":"","ServerHost":"tough-falcons.another.example","ServerPort":9339,"Extra":1.0}`
		sameHost = `{"Id":"","ServerHost":"","ServerPort":443}`
	)
	env := environment("tough-falcons")
	env.ServerPorts = []int{9339, 9340, 9341}
	for _, test := range []struct {
		name, before, want string
		// serverHost is the entry's server host before the update, when it is not the environment's.
		serverHost string
	}{
		{name: "null", before: `null`, want: `[` + own + `,` + own2 + `]`},
		{name: "on other hosts, with a key the CLI does not know", before: `[` + other + `,` + another + `]`, want: `[` + own + `,` + own2 + `,` + other + `,` + another + `]`},
		// The client tries the gateways in order, so one put ahead of the environment's own must stay there.
		{name: "ahead of the environment's own", before: `[` + other + `,` + own + `,` + own2 + `]`, want: `[` + other + `,` + own + `,` + own2 + `]`},
		{name: "between the environment's own", before: `[` + own + `,` + other + `,` + own2 + `]`, want: `[` + own + `,` + other + `,` + own2 + `]`},
		{name: "after a port the environment no longer has", before: `[` + stale + `,` + other + `]`, want: `[` + own + `,` + own2 + `,` + other + `]`},
		// A gateway without a host is on the host of the one before it, or on the server host when it is the first.
		{name: "without a host, after another host", before: `[` + other + `,` + sameHost + `]`, want: `[` + own + `,` + own2 + `,` + other + `,` + sameHost + `]`},
		{name: "without a host, first", before: `[` + sameHost + `,` + other + `]`, want: `[` + own + `,` + own2 + `,` + other + `]`},
		// The server host becomes the environment's again, and the gateway is then the only way to the other host.
		{name: "on the host the server host was changed to", before: `[` + other + `]`, want: `[` + own + `,` + own2 + `,` + other + `]`, serverHost: "tough-falcons.other.example"},
	} {
		t.Run(test.name, func(t *testing.T) {
			serverHost := env.ServerHost
			if test.serverHost != "" {
				serverHost = test.serverHost
			}
			file := `[{"Version":2,"Id":"tough-falcons","ConnectionEndpointConfig":{"ServerHost":"` + serverHost + `","BackupGateways":` + test.before + `}}]`
			out, _, err := Apply([]byte(file), []Environment{env}, current)
			if err != nil {
				t.Fatal(err)
			}
			if got := backupGatewaysJSON(t, out); got != test.want {
				t.Fatalf("got  %s\nwant %s", got, test.want)
			}
			again, changes, err := Apply(out, []Environment{env}, current)
			if err != nil {
				t.Fatal(err)
			}
			if changes[0].Outcome != Unchanged || string(again) != string(out) {
				t.Fatalf("second run changed the file: %+v", changes)
			}
		})
	}
}

func TestEverySDKReleaseKeepsBackupGatewaysOnOtherHosts(t *testing.T) {
	env := environment("tough-falcons")
	for release := MinSDKRelease; release <= 40; release++ {
		format := formatFor(t, release)
		written, _, err := Apply([]byte("[]"), []Environment{env}, format)
		if err != nil {
			t.Fatal(err)
		}
		// Add a gateway by hand to the file the command wrote.
		const list = `"BackupGateways": [`
		edited := strings.Replace(string(written), list, list+`{"Id":"alt","ServerHost":"tough-falcons.other.example","ServerPort":9339},`, 1)
		if edited == string(written) {
			t.Fatalf("release %d: no backup gateways in:\n%s", release, written)
		}
		out, changes, err := Apply([]byte(edited), []Environment{env}, format)
		if err != nil {
			t.Fatal(err)
		}
		if changes[0].Outcome != Unchanged || string(out) != edited {
			t.Errorf("release %d: expected the added gateway to be left alone, got %+v:\n%s", release, changes, out)
		}

		updated := env
		updated.CdnBaseURL = "https://moved-assets.p1.example/"
		out, changes, err = Apply([]byte(edited), []Environment{updated}, format)
		if err != nil {
			t.Fatal(err)
		}
		if changes[0].Outcome != Updated || backupGatewaysJSON(t, out) != backupGatewaysJSON(t, []byte(edited)) {
			t.Errorf("release %d: expected an update that keeps the gateways, got %+v:\n%s", release, changes, out)
		}
	}
}
