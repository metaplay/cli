/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestCheckUnknownSubcommand(t *testing.T) {
	tests := []struct {
		args    string
		wantErr bool
	}{
		{"group nope", true},
		{"group nope --yes", true},
		{"group nope --yes --id=x", true},
		{"group -p dir nope --yes", true},
		{"group nope --help", false},
		{"group --yes", false}, // Cobra reports the unknown flag
		{"group", false},
		{"group sub --yes", false}, // Cobra reports the unknown flag
	}
	for _, tc := range tests {
		t.Run(tc.args, func(t *testing.T) {
			root := &cobra.Command{Use: "app"}
			root.PersistentFlags().StringP("project", "p", "", "")
			group := &cobra.Command{Use: "group"}
			group.AddCommand(&cobra.Command{Use: "sub", Run: func(*cobra.Command, []string) {}})
			root.AddCommand(group)

			err := checkUnknownSubcommand(root, strings.Fields(tc.args))
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), `unknown command "nope" for "app group"`) {
				t.Fatalf("got %v, want unknown command error", err)
			}
		})
	}
}
