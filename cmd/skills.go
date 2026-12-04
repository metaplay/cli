/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"fmt"
	"os"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	"charm.land/lipgloss/v2"
	"github.com/metaplay/cli/internal/tui"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// skillsCmd is the parent for `metaplay skills ...` subcommands. The actual
// behaviour lives in skills_list.go, skills_get.go, skills_install.go.
var skillsCmd = &cobra.Command{
	Use:   "skills",
	Short: "List, try and install the Metaplay skills for coding agents",
	Long: renderLong(nil, `
		The Metaplay skills teach AI coding agents how to work with the Metaplay SDK.

		To use them in an agent session without installing anything, have the agent
		run 'metaplay skills try'. It lists the skills and how to load each one.

		To have agents load them automatically, install them with 'metaplay skills
		install'. It adds thin wrapper files to the project (or your home directory).
		The skills themselves stay in the CLI, and agents fetch them with
		'metaplay skills get'.
	`),
	Example: renderExample(`
		# List the skills and how to load each one, without installing them.
		# Coding agents should run this to discover the available skills.
		metaplay skills try

		# Install the skills into the current project.
		metaplay skills install

		# List the skills shipped with this CLI.
		metaplay skills list

		# Print a skill, or one of its sub-skills.
		metaplay skills get metaplay-develop
		metaplay skills get metaplay-develop-code-review
	`),
}

func init() {
	skillsCmd.GroupID = "project"
	rootCmd.AddCommand(skillsCmd)
}

// printSkillContent writes skill content to stdout. In interactive terminals
// it pretty-prints the markdown via glamour for readability; everywhere else
// (pipes, redirects, CI, --verbose) it writes the exact bytes so AI agents
// and shell pipelines see the raw markdown. Ensures a single trailing newline
// in the raw path; glamour produces its own trailing whitespace.
func printSkillContent(content []byte) {
	if tui.IsInteractiveMode() {
		if rendered, ok := renderMarkdownForTerminal(content); ok {
			fmt.Print(rendered)
			return
		}
	}
	fmt.Print(string(content))
	if len(content) == 0 || content[len(content)-1] != '\n' {
		fmt.Println()
	}
}

// renderMarkdownForTerminal renders markdown to ANSI using glamour, sized to
// the current stdout terminal width. Returns the rendered string and true on
// success; on any error the caller should fall back to raw output so the
// command never breaks.
func renderMarkdownForTerminal(content []byte) (string, bool) {
	width := 100
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 && w < width {
		width = w
	}
	r, err := glamour.NewTermRenderer(
		glamour.WithStyles(skillsStyleConfig()),
		glamour.WithWordWrap(width),
	)
	if err != nil {
		return "", false
	}
	out, err := r.Render(string(content))
	if err != nil {
		return "", false
	}
	// glamour v2 is "pure" and always emits truecolor; downsample to the
	// terminal's actual color profile via lipgloss before printing.
	return lipgloss.Sprint(out), true
}

// skillsStyleConfig picks glamour's dark or light style based on the detected
// terminal background, then blanks the inline-code Prefix/Suffix so spans like
// `file:line` don't render with visible padding around them. The returned value
// is a copy; the package-global style is not mutated.
func skillsStyleConfig() ansi.StyleConfig {
	var s ansi.StyleConfig
	if lipgloss.HasDarkBackground(os.Stdin, os.Stdout) {
		s = styles.DarkStyleConfig
	} else {
		s = styles.LightStyleConfig
	}
	s.Code.Prefix = ""
	s.Code.Suffix = ""
	return s
}
