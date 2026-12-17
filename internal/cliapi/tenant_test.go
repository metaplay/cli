/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package main

import (
	"bytes"
	"os"
	"testing"
)

func TestTenantContractRejectsOtherAudiences(t *testing.T) {
	data, err := os.ReadFile("../tenantapi/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	code, err := generate(data, "tenantapi")
	if err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile("../tenantapi/bindings.gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if string(current) != code {
		t.Fatal("stale tenant client, run go run ./internal/cliapi -tenant")
	}
	for _, change := range [][2]string{{"/tenant/", "/admin/"}, {"MetaplayPortalUserBearer", "ServiceBearer"}} {
		edited := bytes.ReplaceAll(data, []byte(change[0]), []byte(change[1]))
		if _, err := generate(edited, "tenantapi"); err == nil {
			t.Errorf("accepted %s", change[1])
		}
	}
}
