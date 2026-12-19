/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package environmentconfigs

import (
	"encoding/json"
	"fmt"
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
	out, changes, err := Apply([]byte(sampleFile), []Environment{environment("tough-falcons")})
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
	first, _, err := Apply([]byte(sampleFile), envs)
	if err != nil {
		t.Fatal(err)
	}
	second, changes, err := Apply(first, envs)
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
	out, changes, err := Apply(file, nil)
	if err != nil || string(out) != string(file) || len(changes) != 0 {
		t.Fatalf("expected the input back, got %q, %+v, %v", out, changes, err)
	}
}

func TestAddsNewEntryAtTheEnd(t *testing.T) {
	out, changes, err := Apply([]byte(sampleFile+"\n"), []Environment{environment("new-env")})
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
	migrated, _, err := Apply([]byte(sampleFile), []Environment{environment("tough-falcons")})
	if err != nil {
		t.Fatal(err)
	}
	moved := environment("tough-falcons")
	moved.DisplayName = "Renamed"
	moved.AdminAPIBaseURL = "https://moved/api/"
	out, changes, err := Apply(migrated, []Environment{moved})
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
	out, changes, err := Apply([]byte(file), []Environment{environment("tough-falcons")})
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
	out, changes, err := Apply([]byte(file), []Environment{environment("tough-falcons")})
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
	_, changes, err := Apply([]byte(file), []Environment{environment("tough-falcons")})
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Outcome != Updated || changes[0].PreviousID != "" {
		t.Fatalf("unexpected changes %+v", changes)
	}
}

func TestAdditionalServerHostsBecomeBackupGateways(t *testing.T) {
	env := environment("new-env")
	env.ServerPorts = []int{9339, 9340}
	env.AdditionalServerHosts = []string{"new-env.other.example"}
	out, _, err := Apply([]byte("[]"), []Environment{env})
	if err != nil {
		t.Fatal(err)
	}
	gateways := decode(t, out)[0]["ConnectionEndpointConfig"].(map[string]any)["BackupGateways"].([]any)
	var got []string
	for _, gateway := range gateways {
		g := gateway.(map[string]any)
		got = append(got, fmt.Sprintf("%s:%v", g["ServerHost"], g["ServerPort"]))
	}
	want := env.ServerHost + ":9340,new-env.other.example:9339,new-env.other.example:9340"
	if strings.Join(got, ",") != want {
		t.Fatalf("backup gateways = %v, want %s", got, want)
	}
}

func TestEntriesNotNamedAreNeverRemoved(t *testing.T) {
	// An environment the caller cannot see is absent from the input, and its entry must survive.
	out, _, err := Apply([]byte(sampleFile), []Environment{environment("new-env")})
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
		if _, _, err := Apply([]byte(file), []Environment{environment("x")}); err == nil {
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
	_, changes, err := Apply([]byte(file), []Environment{environment("tough-falcons")})
	if err != nil {
		t.Fatal(err)
	}
	if changes[0].Outcome != Migrated {
		t.Fatalf("outcome = %v", changes[0].Outcome)
	}
}

func TestRefusesInvalidEnvironment(t *testing.T) {
	env := environment("tough-falcons")
	env.ServerPorts = nil
	if _, _, err := Apply([]byte("[]"), []Environment{env}); err == nil {
		t.Fatal("expected an error for an environment without ports")
	}
}
