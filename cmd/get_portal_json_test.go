/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/metaplay/cli/pkg/portalapi"
)

func checkCommandJSON(t *testing.T, value any, want string) {
	t.Helper()
	got, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("json = %s\nwant   %s", got, want)
	}
}

func TestSdkVersionList_JSON(t *testing.T) {
	const response = `[
		{"id":"a","version":"v34.2","name":"Earlier","storage_path":"","extra":"ignore"},
		{"version":"36","storage_path":null},
		{"id":"b","version":"34.10","name":"Latest","description":"First\nSecond","is_public":true,
		"is_test_asset":true,"release_date":"2025-03-01","release_notes_url":"https://example.com/notes",
		"storage_path":"sdk/latest.zip","created_at":"2025-02-28T12:00:00Z"}
		]`
	var versions []portalapi.SdkVersionInfo
	if err := json.Unmarshal([]byte(response), &versions); err != nil {
		t.Fatal(err)
	}
	// GetSdkVersions canonicalizes before returning the list to the command.
	portalapi.CanonicalizeSdkVersions(versions)
	items := sdkVersionList(versions)
	// Unknown fields are discarded during decoding, so JSON alone cannot
	// detect a return to serializing the Portal response directly.
	if reflect.TypeOf(items) == reflect.TypeOf(versions) {
		t.Fatal("SDK version output uses the Portal response type")
	}
	checkCommandJSON(t, items, `[{"id":"b","version":"34.10.0","name":"Latest","description":"First\nSecond",`+
		`"is_public":true,"is_test_asset":true,"release_date":"2025-03-01","release_notes_url":"https://example.com/notes",`+
		`"storage_path":"sdk/latest.zip","created_at":"2025-02-28T12:00:00Z"},`+
		`{"id":"a","version":"34.2.0","name":"Earlier","description":null,"is_public":false,"is_test_asset":false,`+
		`"release_date":null,"release_notes_url":null,"storage_path":"","created_at":""}]`)
	checkCommandJSON(t, sdkVersionList(versions[1:2]), "null")
	checkCommandJSON(t, sdkVersionList(nil), "null")
}

func TestServerInfo_JSON(t *testing.T) {
	const response = `{"id":"env","project_id":"project","name":"Demo","url":"https://example.com",
		"created_at":"2025-03-01T00:00:00Z","type":"staging","human_id":"demo-stage",
		"env_domain":"demo.example.com","stack_domain":"stack.example.com","hosting_type":"self-hosted","extra":"ignore"}`
	var env portalapi.EnvironmentInfo
	if err := json.Unmarshal([]byte(response), &env); err != nil {
		t.Fatal(err)
	}
	info := newServerInfo(&env, &helmReleaseInfo{Name: "game", Revision: 2}, &deploymentImageInfo{ImageTag: "latest"})
	if reflect.TypeOf(info.PortalInfo) == reflect.TypeOf(&env) {
		t.Fatal("portal_info uses the Portal response type")
	}
	checkCommandJSON(t, info, `{"portal_info":{"id":"env","project_id":"project","name":"Demo","url":"https://example.com",`+
		`"created_at":"2025-03-01T00:00:00Z","type":"staging","human_id":"demo-stage",`+
		`"env_domain":"demo.example.com","stack_domain":"stack.example.com","hosting_type":"self-hosted"},`+
		`"helm_release":{"name":"game","status":"","chart_name":"","chart_version":"","namespace":"","last_deployed":"0001-01-01T00:00:00Z","revision":2},`+
		`"image_info":{"tag":"latest","build_number":"","commit_id":"","sdk_version":"","creation_time":"0001-01-01T00:00:00Z"}}`)
	checkCommandJSON(t, newServerInfo(nil, nil, nil), `{"portal_info":null,"helm_release":null,"image_info":null}`)
}

func TestOrgListItems_Empty(t *testing.T) {
	checkCommandJSON(t, orgListItems(nil), "[]")
}
