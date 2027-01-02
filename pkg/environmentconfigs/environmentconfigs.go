/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

// Package environmentconfigs updates a game client's environment configs: the EnvironmentConfigs.json file of a
// project that uses the Metaplay SDK, Release 32 or later. Where the file lives depends on the game engine. Unity
// is the one engine with environment configs so far, so the file is merged and written as the Unity editor does.
//
// It applies the same changes the Unity editor applies when an environment's config is pasted into its
// Environment Configs window, with three differences: an entry's own ClientLoggingConfig is kept, so are its
// backup gateways on other hosts than the environment's, and an environment that both an old-format entry and an
// entry with its human ID point to is left alone instead of becoming a duplicate. Every key it does not own is
// kept with its value and in its place, including the game's own fields. A changed file is written as the Unity
// editor writes it, so a file the editor wrote changes only where an entry changed. It never removes an entry.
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

	"github.com/metaplay/cli/pkg/portalapi"
)

// UnityFilePath is the environment config file's path, relative to the Unity project's root.
var UnityFilePath = filepath.Join("ProjectSettings", "Metaplay", "EnvironmentConfigs.json")

// UnityLegacyFilePath is where SDK releases before the move to ProjectSettings kept the file. The Unity editor
// refuses to load when both files exist and differ, so a project still holding it must be migrated in Unity.
var UnityLegacyFilePath = filepath.Join("Assets", "Resources", "Metaplay", "Editor", "EnvironmentConfigs.json")

// Environment is what a game client and the Unity editor need to reach one environment.
type Environment struct {
	HumanID         string
	DisplayName     string
	Type            portalapi.EnvironmentType
	ServerHost      string
	ServerPorts     []int
	WebSocketPorts  []int
	TLS             bool
	CdnBaseURL      string
	PublicWebAPIURL string
	AdminAPIBaseURL string
	OAuth2          OAuth2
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

// Format is how a release of the Metaplay SDK stores an environment in the file.
//
// LEGACY: SDK Releases 32 and 33 store an environment differently from Release 34 and later. Every piece of code
// for those two releases is marked \todo legacy-sdk-32-33. Remove them all, and raise MinSDKRelease to 34, when
// Release 34 is the oldest supported SDK release: `git grep 'legacy-sdk-32-33'` lists them.
type Format struct {
	// \todo legacy-sdk-32-33: remove with applyByName.
	// byName is the format of Releases 32 and 33: an entry's Id is the environment's name, and it has no Version.
	byName bool
	// \todo legacy-sdk-32-33: remove, every release from 33 writes the display name.
	// displayName is whether the release's editor also writes the environment's name as the display name.
	displayName bool
	// mutationDetection is whether the release's entries have GameConfigMutationDetection.
	mutationDetection bool
	// \todo legacy-sdk-32-33: remove with WithOtherEnvironmentNames.
	// otherNames are the names of the project's environments that are not given to Apply.
	otherNames []string
}

// WithOtherEnvironmentNames returns the format with the names of the project's environments that are not given to
// Apply, such as those with no config. Releases 32 and 33 find an entry by the environment's name, so Apply must
// know every name to leave alone an entry that could be another environment's.
// \todo legacy-sdk-32-33: remove.
func (format Format) WithOtherEnvironmentNames(names []string) Format {
	format.otherNames = names
	return format
}

// MinSDKRelease is the oldest SDK release whose file this package can write.
// \todo legacy-sdk-32-33: raise to 34.
const MinSDKRelease = 32

// FormatForSDK returns the format an SDK release uses, by the release's major version. It reports false for a
// release older than MinSDKRelease.
func FormatForSDK(release int) (Format, bool) {
	if release < MinSDKRelease {
		return Format{}, false
	}
	// \todo legacy-sdk-32-33: drop byName and displayName.
	return Format{byName: release < 34, displayName: release >= 33, mutationDetection: release >= 38}, true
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
	// Conflict means more than one entry is the environment's: two with its ID, or an old-format entry for its server host and an
	// entry with its human ID, or two old-format entries for its server host. Updating one would leave the other
	// behind as a stale duplicate, so none is touched.
	Conflict
	// \todo legacy-sdk-32-33: remove SharedName.
	// SharedName means another environment has the same name, in a release that finds an entry by the name. No
	// entry is changed.
	SharedName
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

// IsDuplicateID reports whether a Conflict is between two entries that have the same Id.
func (change Change) IsDuplicateID() bool {
	return change.Outcome == Conflict && change.PreviousID == change.ConflictingID
}

// Check reports why the environment config file's contents cannot be read, or nil when they can.
func Check(file []byte) error {
	_, err := parseEntries(file)
	return err
}

// Apply writes each environment's config into the environment config file's contents, as pasting it into
// the Unity editor's Environment Configs window of that SDK release would. It refuses an environment that fails
// Validate, so an incomplete config is never written.
//
// It returns the file's new contents, which are the input bytes themselves when nothing changed, and one
// Change for each environment, in order.
func Apply(file []byte, environments []Environment, format Format) ([]byte, []Change, error) {
	entries, err := parseEntries(file)
	if err != nil {
		return nil, nil, err
	}

	for _, env := range environments {
		if err := env.Validate(); err != nil {
			return nil, nil, fmt.Errorf("environment %s: %w", env.HumanID, err)
		}
	}

	// \todo legacy-sdk-32-33: remove names, and the check that uses it.
	// Releases 32 and 33 find an entry by the environment's name, so two environments with one name would
	// overwrite each other's entry.
	countByName := make(map[string]int)
	if format.byName {
		for _, env := range environments {
			countByName[env.DisplayName]++
		}
		for _, name := range format.otherNames {
			countByName[name]++
		}
	}

	changes := make([]Change, 0, len(environments))
	changed := false
	for _, env := range environments {
		if countByName[env.DisplayName] > 1 {
			changes = append(changes, Change{HumanID: env.HumanID, Outcome: SharedName})
			continue
		}
		change, added := format.apply(entries, env)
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
func (format Format) apply(entries []*entry, env Environment) (Change, *entry) {
	// \todo legacy-sdk-32-33: remove this branch.
	if format.byName {
		return format.applyByName(entries, env)
	}
	byID, byIDAgain, byHost, byHostAgain := -1, false, -1, -1
	for i, e := range entries {
		if e.id() == env.HumanID {
			if byID < 0 {
				byID = i
			} else {
				byIDAgain = true
			}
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

	case byIDAgain:
		return Change{HumanID: env.HumanID, Outcome: Conflict, PreviousID: env.HumanID, ConflictingID: env.HumanID}, nil

	case byHost >= 0 && byID >= 0 && byHost != byID:
		return Change{HumanID: env.HumanID, Outcome: Conflict, PreviousID: entries[byHost].id(), ConflictingID: env.HumanID}, nil

	case byHost >= 0:
		e := entries[byHost]
		previous := e.id()
		e.setCurrentVersion()
		e.set("Id", mustMarshal(env.HumanID))
		format.setOwned(e, env)
		if previous == env.HumanID {
			// The entry already had the human ID, so only its format is new.
			change.Outcome = Updated
		} else {
			change.Outcome, change.PreviousID = Migrated, previous
		}
		return change, nil

	case byID >= 0:
		if format.setOwned(entries[byID], env) {
			change.Outcome = Updated
		}
		return change, nil

	default:
		// The game's own fields are left out, so the SDK's defaults apply.
		e := &entry{values: map[string]json.RawMessage{}}
		e.setCurrentVersion()
		e.set("Id", mustMarshal(env.HumanID))
		e.set("DisplayName", mustMarshal(env.DisplayName))
		e.set("Description", json.RawMessage("null"))
		format.setOwned(e, env)
		if format.mutationDetection {
			e.set("GameConfigMutationDetection", defaultGameConfigMutationDetection)
		}
		change.Outcome = Added
		return change, e
	}
}

// applyByName finds the environment's entry as the Unity editor of Releases 32 and 33 does: the entry whose Id
// is the environment's name. It updates that entry in place, or returns a new one to append. Renaming an
// environment in the Portal therefore adds a second entry, as it does in those editors.
// \todo legacy-sdk-32-33: remove this function.
func (format Format) applyByName(entries []*entry, env Environment) (Change, *entry) {
	change := Change{HumanID: env.HumanID, Outcome: Unchanged}
	var match *entry
	for _, e := range entries {
		if e.id() != env.DisplayName {
			continue
		}
		if match != nil {
			return Change{HumanID: env.HumanID, Outcome: Conflict, PreviousID: env.DisplayName, ConflictingID: env.DisplayName}, nil
		}
		match = e
	}
	if match != nil {
		if format.setOwned(match, env) {
			change.Outcome = Updated
		}
		return change, nil
	}
	e := &entry{values: map[string]json.RawMessage{}}
	e.set("Id", mustMarshal(env.DisplayName))
	e.set("DisplayName", json.RawMessage("null"))
	e.set("Description", json.RawMessage("null"))
	e.set("DoNotBuildForDevices", json.RawMessage("false"))
	format.setOwned(e, env)
	change.Outcome = Added
	return change, e
}

// setOwned writes the settings a paste from the Portal owns into the entry, and reports whether any changed.
// An entry's own logging config is kept, so a developer's log level overrides survive. So are its backup gateways on
// other hosts.
func (format Format) setOwned(e *entry, env Environment) bool {
	updated := false
	// \todo legacy-sdk-32-33: set the display name unconditionally.
	if format.displayName {
		updated = e.set("DisplayName", mustMarshal(env.DisplayName))
	}
	updated = e.set("ConnectionEndpointConfig", mustMarshal(format.connectionEndpointConfig(env, e.mergedBackupGateways(env)))) || updated
	updated = e.setIfMissing("ClientLoggingConfig", defaultClientLoggingConfig) || updated
	updated = e.set("ClientGameConfigBuildApiConfig", mustMarshal(format.clientGameConfigBuildAPIConfig(env))) || updated
	return updated
}

// The structs below follow the SDK's C# types: their field order is the order the Unity editor writes.

type serverGateway struct {
	ID         string `json:"Id"`
	ServerHost string `json:"ServerHost"`
	ServerPort int    `json:"ServerPort"`
}

type connectionEndpoint struct {
	ServerHost             string            `json:"ServerHost"`
	ServerPort             int               `json:"ServerPort"`
	ServerPortForWebSocket int               `json:"ServerPortForWebSocket"`
	EnableTLS              bool              `json:"EnableTls"`
	CdnBaseURL             string            `json:"CdnBaseUrl"`
	PublicWebAPIURL        string            `json:"PublicWebApiUrl"`
	CommitIDCheckRule      string            `json:"CommitIdCheckRule,omitempty"` // \todo legacy-sdk-32-33: Releases 32 and 33 only.
	BackupGateways         []json.RawMessage `json:"BackupGateways"`
	IsOfflineMode          bool              `json:"IsOfflineMode"`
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
	GameConfigPublishPolicy             string         `json:"GameConfigPublishPolicy,omitempty"` // \todo legacy-sdk-32-33: Releases 32 and 33 only.
	AdminAPIAuthenticationTokenProvider string         `json:"AdminApiAuthenticationTokenProvider"`
	AdminAPICredentialsPath             string         `json:"AdminApiCredentialsPath"`
	AdminAPIUseOpenIDConnectIDToken     *bool          `json:"AdminApiUseOpenIdConnectIdToken,omitempty"` // \todo legacy-sdk-32-33: Releases 32 and 33 only.
	AdminAPIOAuth2Settings              oauth2Settings `json:"AdminApiOAuth2Settings"`
}

// The Unity editor gives a pasted environment this logging config. An existing entry keeps its own, so that
// running the command does not undo a developer's log level overrides.
var defaultClientLoggingConfig = json.RawMessage(`{"LogLevel":"Debug","LogLevelOverrides":[]}`)

// What the SDK gives an entry that has no GameConfigMutationDetection.
var defaultGameConfigMutationDetection = json.RawMessage(`{"Enabled":true,"CheckIntervalSeconds":30.0}`)

// backupGateways returns the gateways to the environment's server ports after the first, which is the primary one.
func (env Environment) backupGateways() []json.RawMessage {
	gateways := []json.RawMessage{}
	for _, port := range env.ServerPorts[1:] {
		gateways = append(gateways, mustMarshal(serverGateway{ServerHost: env.ServerHost, ServerPort: port}))
	}
	return gateways
}

func (format Format) connectionEndpointConfig(env Environment, backupGateways []json.RawMessage) connectionEndpoint {
	webSocketPort := 0
	if len(env.WebSocketPorts) > 0 {
		webSocketPort = env.WebSocketPorts[0]
	}
	// \todo legacy-sdk-32-33: remove commitIDCheckRule and the connectionEndpoint field it fills.
	// The editors of Releases 32 and 33 pick these from the environment's type.
	commitIDCheckRule := ""
	if format.byName {
		commitIDCheckRule = "Disabled"
		if env.Type == portalapi.EnvironmentTypeDevelopment {
			commitIDCheckRule = "OnlyIfDefined"
		}
	}
	return connectionEndpoint{
		CommitIDCheckRule:      commitIDCheckRule,
		ServerHost:             env.ServerHost,
		ServerPort:             env.ServerPorts[0],
		ServerPortForWebSocket: webSocketPort,
		EnableTLS:              env.TLS,
		CdnBaseURL:             env.CdnBaseURL,
		PublicWebAPIURL:        env.PublicWebAPIURL,
		BackupGateways:         backupGateways,
	}
}

func (format Format) clientGameConfigBuildAPIConfig(env Environment) gameConfigBuildAPIConfig {
	// \todo legacy-sdk-32-33: remove publishPolicy and useIDToken and the fields they fill.
	publishPolicy := ""
	var useIDToken *bool
	if format.byName {
		publishPolicy = "UploadOnly"
		if env.Type == portalapi.EnvironmentTypeDevelopment {
			publishPolicy = "AskForConfirmation"
		}
		// The Metaplay Portal's export has always given these releases true.
		yes := true
		useIDToken = &yes
	}
	return gameConfigBuildAPIConfig{
		GameConfigPublishPolicy:             publishPolicy,
		AdminAPIUseOpenIDConnectIDToken:     useIDToken,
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

// mustMarshal encodes a value as the Unity editor writes it, without HTML escaping. It is only given strings, the
// structs above and JSON read from the file, which always encode.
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

// setCurrentVersion sets the entry's Version to the current format's. An entry without one gets the key where the
// Unity editor writes it, right before Id, so that the editor's next save does not move it.
func (e *entry) setCurrentVersion() {
	if _, ok := e.values["Version"]; !ok {
		e.keys = slices.Insert(e.keys, max(slices.Index(e.keys, "Id"), 0), "Version")
	}
	e.values["Version"] = json.RawMessage("2")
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

// mergedBackupGateways returns the entry's backup gateways with the environment's written into them. The gateways on
// the environment's server host are the CLI's own, and are replaced. A gateway on any other host was added by hand,
// such as one on an alternative domain, and is kept as it is. The game client tries the gateways in order, so the
// CLI's own take the places of the ones they replace.
func (e *entry) mergedBackupGateways(env Environment) []json.RawMessage {
	var connection connectionEndpoint
	_ = json.Unmarshal(e.values["ConnectionEndpointConfig"], &connection)

	own := env.backupGateways()
	merged := []json.RawMessage{}
	ownEnd := 0
	// A gateway without a host is on the host of the gateway before it, or on the server host when it is the first.
	host := env.ServerHost
	for _, raw := range connection.BackupGateways {
		var gateway serverGateway
		_ = json.Unmarshal(raw, &gateway)
		if gateway.ServerHost != "" {
			host = gateway.ServerHost
		}
		if !strings.EqualFold(host, env.ServerHost) {
			merged = append(merged, raw)
			continue
		}
		if len(own) > 0 {
			merged = append(merged, own[0])
			own = own[1:]
		}
		ownEnd = len(merged)
	}
	return slices.Insert(merged, ownEnd, own...)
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
