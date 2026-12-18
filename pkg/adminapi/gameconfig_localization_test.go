/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package adminapi

import (
	"strings"
	"testing"
	"time"
)

func TestParseEntries(t *testing.T) {
	entries, err := parseEntries([]byte(`[
		{"id":"a","name":"First","isActive":true,"isArchived":false,"bestEffortStatus":"Success","buildStartedAt":"2026-12-01T10:00:00.0000000Z","publishedAt":null},
		{"id":"b","isArchived":true,"bestEffortStatus":"Failed","buildStartedAt":"2026-12-02T10:00:00.0000000Z","publishedAt":"2026-12-03T10:00:00.0000000Z","publishBlockingErrors":[{"errorType":"StringException","fullException":"boom\nat X"}]}
	]`), "game configs")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(entries) != 2 || entries[0].ID != "a" || !entries[0].IsActive || entries[0].Name != "First" || entries[0].BestEffortStatus != "Success" {
		t.Fatalf("got entries %+v", entries)
	}
	if !entries[0].BuildStartedAt.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) || entries[0].PublishedAt != nil {
		t.Errorf("got times %v, %v", entries[0].BuildStartedAt, entries[0].PublishedAt)
	}
	if !entries[1].IsArchived || entries[1].PublishedAt == nil || len(entries[1].PublishBlockingErrors) != 1 || entries[1].PublishBlockingErrors[0].ErrorType != "StringException" {
		t.Errorf("got entry %+v", entries[1])
	}
	if !strings.HasPrefix(string(entries[0].Raw), `{"id":"a"`) || !strings.HasSuffix(string(entries[0].Raw), `"publishedAt":null}`) {
		t.Errorf("got raw entry %s", entries[0].Raw)
	}
}
