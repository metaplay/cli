/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import "testing"

func TestValidateFormat(t *testing.T) {
	if err := validateFormat("text"); err != nil {
		t.Errorf("text should be valid, got %v", err)
	}
	if err := validateFormat("json"); err != nil {
		t.Errorf("json should be valid, got %v", err)
	}
	if err := validateFormat("yaml"); err == nil {
		t.Error("yaml should be invalid")
	}
	if err := validateFormat(""); err == nil {
		t.Error("empty should be invalid")
	}
}
