/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package names

import "testing"

func TestEnvironmentNames(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		valid     bool
	}{
		{"QA East", "qaeast", true}, {"Café-West", "cafewest", true}, {"QA♥", "qalove", true}, {"♥♥", "lovelove", true},
		{"QA東京", "qa", true}, {"東京", "", false}, {"Игры", "igry", true}, {"QA & Test", "qaandtest", true},
		{"QA🚀", "qa", true}, {"A-", "a", false}, {"QA+", "qa", false}, {"--QA", "qa", true},
	} {
		if Slug(tc.name) != tc.key || ValidEnvironment(tc.name) != tc.valid {
			t.Errorf("%q: got %q, valid %t", tc.name, Slug(tc.name), ValidEnvironment(tc.name))
		}
	}
}
