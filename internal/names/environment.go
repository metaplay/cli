/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package names

import (
	"regexp"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/unicode/norm"
)

var allowed = regexp.MustCompile("^[\\p{L}\\p{N}" + emojiClass + " !\"@#$%&/()\\[\\]=?^*'_,.;:|<>-]+$")

var slugCharacters = func() map[rune]string {
	table := make(map[rune]string)
	for replacement, characters := range replacements {
		for _, r := range characters {
			table[r] = replacement
		}
	}
	return table
}()

// Slug produces the comparison key used for environment name uniqueness.
func Slug(name string) string {
	var key strings.Builder
	for _, r := range norm.NFC.String(name) {
		key.WriteString(slugCharacters[r])
	}
	return key.String()
}

// ValidEnvironment checks the display name in UTF-16 units and the ASCII slug separately.
func ValidEnvironment(name string) bool {
	if length := len(utf16.Encode([]rune(name))); length < 2 || length > 50 || !allowed.MatchString(name) {
		return false
	}
	n := len(Slug(name))
	return n >= 2 && n <= 50
}
