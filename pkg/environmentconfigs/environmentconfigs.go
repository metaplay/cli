/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

// Package environmentconfigs updates a game client's environment configs: the EnvironmentConfigs.json file of a
// project that uses the Metaplay SDK, Release 34 or later. Where the file lives depends on the game engine. Unity
// is the one engine with environment configs so far, so the file is merged and written as the Unity editor does.
//
// It applies the same changes the Unity editor applies when an environment's config is pasted into its
// Environment Configs window, with two differences: an entry's own ClientLoggingConfig is kept, and an
// environment that both an old-format entry and an entry with its human ID point to is left alone instead of
// becoming a duplicate. Every key it does not own is kept with its value and in its place, including the game's
// own fields. A changed file is written as the Unity editor writes it, so a file the editor wrote changes only
// where an entry changed. It never removes an entry.
package environmentconfigs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
)

// UnityFilePath is the environment config file's path, relative to the Unity project's root.
var UnityFilePath = filepath.Join("ProjectSettings", "Metaplay", "EnvironmentConfigs.json")

// UnityLegacyFilePath is where SDK releases before the move to ProjectSettings kept the file. The Unity editor
// refuses to load when both files exist and differ, so a project still holding it must be migrated in Unity.
var UnityLegacyFilePath = filepath.Join("Assets", "Resources", "Metaplay", "Editor", "EnvironmentConfigs.json")

// Environment is what a game client and the Unity editor need to reach one environment.
type Environment struct {
	HumanID     string
	DisplayName string
	ServerHost  string
	// AdditionalServerHosts are the environment's game server names outside its stack's own domain. The client
	// falls back to them when it cannot connect to ServerHost.
	AdditionalServerHosts []string
	ServerPorts           []int
	WebSocketPorts        []int
	TLS                   bool
	CdnBaseURL            string
	PublicWebAPIURL       string
	AdminAPIBaseURL       string
	OAuth2                OAuth2
}

// OAuth2 is how the Unity editor signs in to the environment's admin API.
type OAuth2 struct {
	ClientID              string
	ClientSecret          string
	Audience              string
	AuthorizationEndpoint string
	TokenEndpoint         string
	LocalCallback         string
	UseStateParameter     bool
}

// Validate reports the first value the Unity editor requires that the environment lacks. The editor refuses
// a pasted config with any of these missing, so an environment failing this must not be written.
func (env Environment) Validate() error {
	required := []struct{ name, value string }{
		{"human ID", env.HumanID},
		{"display name", env.DisplayName},
		{"server host", env.ServerHost},
		{"CDN base URL", env.CdnBaseURL},
		{"admin API base URL", env.AdminAPIBaseURL},
		{"OAuth2 client ID", env.OAuth2.ClientID},
		{"OAuth2 client secret", env.OAuth2.ClientSecret},
		{"OAuth2 audience", env.OAuth2.Audience},
		{"OAuth2 authorization endpoint", env.OAuth2.AuthorizationEndpoint},
		{"OAuth2 token endpoint", env.OAuth2.TokenEndpoint},
		{"OAuth2 local callback", env.OAuth2.LocalCallback},
	}
	for _, field := range required {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("no %s", field.name)
		}
	}
	if len(env.ServerPorts) == 0 {
		return errors.New("no server ports")
	}
	for _, port := range slices.Concat(env.ServerPorts, env.WebSocketPorts) {
		if port < 1 || port > 65535 {
			return fmt.Errorf("invalid port %d", port)
		}
	}
	return nil
}

// Outcome is what Apply did to one environment's entry.
type Outcome int

const (
	// Unchanged means the entry already held the environment's config.
	Unchanged Outcome = iota
	// Updated means an entry with the environment's human ID as its Id was updated.
	Updated
	// Migrated means an old-format entry for the same server host was updated and its Id became the human ID.
	Migrated
	// Added means the file had no entry for the environment, and one was appended.
	Added
	// Conflict means more than one entry is the environment's: an old-format entry for its server host and an
	// entry with its human ID, or two old-format entries for its server host. Updating one would leave the other
	// behind as a stale duplicate, so none is touched.
	Conflict
)

// Change is what Apply did for one environment.
type Change struct {
	HumanID string
	Outcome Outcome
	// PreviousID is the Id a Migrated entry had before, or the old-format entry's Id for a Conflict.
	PreviousID string
	// ConflictingID is the Id of the other entry of a Conflict.
	ConflictingID string
}

// Check reports why the environment config file's contents cannot be read, or nil when they can.
func Check(file []byte) error {
	_, err := parseEntries(file)
	return err
}

// Apply writes each environment's config into the environment config file's contents, as pasting it into
// the Unity editor's Environment Configs window would. It refuses an environment that fails Validate, so an
// incomplete config is never written.
//
// It returns the file's new contents, which are the input bytes themselves when nothing changed, and one
// Change for each environment, in order.
func Apply(file []byte, environments []Environment) ([]byte, []Change, error) {
	entries, err := parseEntries(file)
	if err != nil {
		return nil, nil, err
	}

	for _, env := range environments {
		if err := env.Validate(); err != nil {
			return nil, nil, fmt.Errorf("environment %s: %w", env.HumanID, err)
		}
	}

	changes := make([]Change, 0, len(environments))
	changed := false
	for _, env := range environments {
		change, added := apply(entries, env)
		if added != nil {
			entries = append(entries, added)
		}
		changes = append(changes, change)
		changed = changed || change.Outcome == Updated || change.Outcome == Migrated || change.Outcome == Added
	}
	if !changed {
		return file, changes, nil
	}
	out, err := render(entries, file)
	if err != nil {
		return nil, nil, err
	}
	return out, changes, nil
}

// apply finds the environment's entry as the Unity editor does: first an old-format entry for the same server
// host, then the entry with the human ID. It updates that entry in place, or returns a new one to append.
func apply(entries []*entry, env Environment) (Change, *entry) {
	byID, byHost, byHostAgain := -1, -1, -1
	for i, e := range entries {
		if byID < 0 && e.id() == env.HumanID {
			byID = i
		}
		if e.version() == 1 && e.serverHost() == env.ServerHost {
			if byHost < 0 {
				byHost = i
			} else if byHostAgain < 0 {
				byHostAgain = i
			}
		}
	}

	change := Change{HumanID: env.HumanID, Outcome: Unchanged}
	switch {
	case byHostAgain >= 0:
		return Change{HumanID: env.HumanID, Outcome: Conflict, PreviousID: entries[byHost].id(), ConflictingID: entries[byHostAgain].id()}, nil

	case byHost >= 0 && byID >= 0 && byHost != byID:
		return Change{HumanID: env.HumanID, Outcome: Conflict, PreviousID: entries[byHost].id(), ConflictingID: env.HumanID}, nil

	case byHost >= 0:
		e := entries[byHost]
		previous := e.id()
		updated := e.set("Version", json.RawMessage("2"))
		updated = e.set("Id", mustMarshal(env.HumanID)) || updated
		switch {
		case !setOwned(e, env) && !updated:
		case previous == env.HumanID:
			// The entry already had the human ID, so only its format is new.
			change.Outcome = Updated
		default:
			change.Outcome, change.PreviousID = Migrated, previous
		}
		return change, nil

	case byID >= 0:
		if setOwned(entries[byID], env) {
			change.Outcome = Updated
		}
		return change, nil

	default:
		// The game's own fields and GameConfigMutationDetection are left out, so the SDK's defaults apply.
		e := &entry{values: map[string]json.RawMessage{}}
		e.set("Version", json.RawMessage("2"))
		e.set("Id", mustMarshal(env.HumanID))
		e.set("DisplayName", mustMarshal(env.DisplayName))
		e.set("Description", json.RawMessage("null"))
		setOwned(e, env)
		change.Outcome = Added
		return change, e
	}
}

// setOwned writes the settings a paste from the Portal owns into the entry, and reports whether any changed.
// An entry's own logging config is kept, so a developer's log level overrides survive.
func setOwned(e *entry, env Environment) bool {
	updated := e.set("DisplayName", mustMarshal(env.DisplayName))
	updated = e.set("ConnectionEndpointConfig", mustMarshal(connectionEndpointConfig(env))) || updated
	updated = e.setIfMissing("ClientLoggingConfig", defaultClientLoggingConfig) || updated
	updated = e.set("ClientGameConfigBuildApiConfig", mustMarshal(clientGameConfigBuildAPIConfig(env))) || updated
	return updated
}

// The structs below follow the SDK's C# types: their field order is the order the Unity editor writes.

type serverGateway struct {
	ID         string `json:"Id"`
	ServerHost string `json:"ServerHost"`
	ServerPort int    `json:"ServerPort"`
}

type connectionEndpoint struct {
	ServerHost             string          `json:"ServerHost"`
	ServerPort             int             `json:"ServerPort"`
	ServerPortForWebSocket int             `json:"ServerPortForWebSocket"`
	EnableTLS              bool            `json:"EnableTls"`
	CdnBaseURL             string          `json:"CdnBaseUrl"`
	PublicWebAPIURL        string          `json:"PublicWebApiUrl"`
	BackupGateways         []serverGateway `json:"BackupGateways"`
	IsOfflineMode          bool            `json:"IsOfflineMode"`
}

type oauth2Settings struct {
	ClientID              string   `json:"ClientId"`
	ClientSecret          string   `json:"ClientSecret"`
	AuthorizationEndpoint string   `json:"AuthorizationEndpoint"`
	TokenEndpoint         string   `json:"TokenEndpoint"`
	Audience              string   `json:"Audience"`
	LocalCallbackURLs     []string `json:"LocalCallbackUrls"`
	UseStateParameter     bool     `json:"UseStateParameter"`
}

type gameConfigBuildAPIConfig struct {
	AdminAPIBaseURL                     string         `json:"AdminApiBaseUrl"`
	AdminAPIAuthenticationTokenProvider string         `json:"AdminApiAuthenticationTokenProvider"`
	AdminAPICredentialsPath             string         `json:"AdminApiCredentialsPath"`
	AdminAPIOAuth2Settings              oauth2Settings `json:"AdminApiOAuth2Settings"`
}

// The Unity editor gives a pasted environment this logging config. An existing entry keeps its own, so that
// running the command does not undo a developer's log level overrides.
var defaultClientLoggingConfig = json.RawMessage(`{"LogLevel":"Debug","LogLevelOverrides":[]}`)

func connectionEndpointConfig(env Environment) connectionEndpoint {
	webSocketPort := 0
	if len(env.WebSocketPorts) > 0 {
		webSocketPort = env.WebSocketPorts[0]
	}
	// The first port on the server host is the primary gateway. The rest of its ports, and then every port on
	// each additional host, are backup gateways.
	backups := []serverGateway{}
	for _, port := range env.ServerPorts[1:] {
		backups = append(backups, serverGateway{ServerHost: env.ServerHost, ServerPort: port})
	}
	for _, host := range env.AdditionalServerHosts {
		for _, port := range env.ServerPorts {
			backups = append(backups, serverGateway{ServerHost: host, ServerPort: port})
		}
	}
	return connectionEndpoint{
		ServerHost:             env.ServerHost,
		ServerPort:             env.ServerPorts[0],
		ServerPortForWebSocket: webSocketPort,
		EnableTLS:              env.TLS,
		CdnBaseURL:             env.CdnBaseURL,
		PublicWebAPIURL:        env.PublicWebAPIURL,
		BackupGateways:         backups,
	}
}

func clientGameConfigBuildAPIConfig(env Environment) gameConfigBuildAPIConfig {
	return gameConfigBuildAPIConfig{
		AdminAPIBaseURL:                     env.AdminAPIBaseURL,
		AdminAPIAuthenticationTokenProvider: "OAuth2",
		AdminAPIOAuth2Settings: oauth2Settings{
			ClientID:              env.OAuth2.ClientID,
			ClientSecret:          env.OAuth2.ClientSecret,
			AuthorizationEndpoint: env.OAuth2.AuthorizationEndpoint,
			TokenEndpoint:         env.OAuth2.TokenEndpoint,
			Audience:              env.OAuth2.Audience,
			LocalCallbackURLs:     []string{env.OAuth2.LocalCallback},
			UseStateParameter:     env.OAuth2.UseStateParameter,
		},
	}
}

// mustMarshal encodes a value as the Unity editor writes it, without HTML escaping. It is only given strings and
// the structs above, which always encode.
func mustMarshal(value any) json.RawMessage {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		panic(err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// entry is one environment's object in the file, with its keys in their original order.
type entry struct {
	keys   []string
	values map[string]json.RawMessage
}

// set replaces a key's value, or appends the key, and reports whether that changed the entry.
func (e *entry) set(key string, value json.RawMessage) bool {
	existing, ok := e.values[key]
	if !ok {
		e.keys = append(e.keys, key)
	} else if sameJSON(existing, value) {
		return false
	}
	e.values[key] = value
	return true
}

func (e *entry) setIfMissing(key string, value json.RawMessage) bool {
	if _, ok := e.values[key]; ok {
		return false
	}
	return e.set(key, value)
}

func (e *entry) id() string {
	var id string
	_ = json.Unmarshal(e.values["Id"], &id)
	return id
}

// version is the entry's format version. The SDK reads a missing Version as 1.
func (e *entry) version() int {
	raw, ok := e.values["Version"]
	if !ok {
		return 1
	}
	// Newtonsoft also reads a version written as a string.
	var version json.Number
	if err := json.Unmarshal(bytes.Trim(raw, `"`), &version); err != nil {
		return 0
	}
	parsed, err := version.Int64()
	if err != nil {
		return 0
	}
	return int(parsed)
}

func (e *entry) serverHost() string {
	var connection struct{ ServerHost string }
	_ = json.Unmarshal(e.values["ConnectionEndpointConfig"], &connection)
	return connection.ServerHost
}

func sameJSON(a, b json.RawMessage) bool {
	var compactA, compactB bytes.Buffer
	if json.Compact(&compactA, a) != nil || json.Compact(&compactB, b) != nil {
		return false
	}
	return bytes.Equal(compactA.Bytes(), compactB.Bytes())
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func parseEntries(file []byte) ([]*entry, error) {
	var raws []json.RawMessage
	if err := json.Unmarshal(bytes.TrimPrefix(file, utf8BOM), &raws); err != nil {
		return nil, fmt.Errorf("expected a JSON array of environment configs: %w", err)
	}
	if raws == nil {
		return nil, errors.New("expected a JSON array of environment configs, found null")
	}
	entries := make([]*entry, 0, len(raws))
	for i, raw := range raws {
		e, err := parseEntry(raw)
		if err != nil {
			return nil, fmt.Errorf("environment config at index %d: %w", i, err)
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func parseEntry(raw json.RawMessage) (*entry, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("expected a JSON object")
	}
	e := &entry{values: map[string]json.RawMessage{}}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if !ok {
			return nil, errors.New("expected a key")
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		// A repeated key keeps its first position and its last value, which is the one the SDK reads.
		if _, seen := e.values[key]; !seen {
			e.keys = append(e.keys, key)
		}
		e.values[key] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the object")
	}
	return e, nil
}

// render writes the entries as the Unity editor does: indented by two spaces, with LF line endings. Values are
// written as they were read, so in a file the editor wrote, an entry nothing changed keeps its bytes. A byte order
// mark or a final newline in the original file is kept.
func render(entries []*entry, original []byte) ([]byte, error) {
	var compact bytes.Buffer
	compact.WriteByte('[')
	for i, e := range entries {
		if i > 0 {
			compact.WriteByte(',')
		}
		compact.WriteByte('{')
		for j, key := range e.keys {
			if j > 0 {
				compact.WriteByte(',')
			}
			compact.Write(mustMarshal(key))
			compact.WriteByte(':')
			if err := json.Compact(&compact, e.values[key]); err != nil {
				return nil, err
			}
		}
		compact.WriteByte('}')
	}
	compact.WriteByte(']')

	var out bytes.Buffer
	if bytes.HasPrefix(original, utf8BOM) {
		out.Write(utf8BOM)
	}
	if err := json.Indent(&out, compact.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	if bytes.HasSuffix(bytes.TrimRight(original, " \t"), []byte("\n")) {
		out.WriteByte('\n')
	}
	return out.Bytes(), nil
}
