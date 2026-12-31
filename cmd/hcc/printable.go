package main

import (
	"regexp"
	"strings"
)

var (
	coloured = regexp.MustCompile(`^\x1b\[(?:[0-9;:]*m|K)$`)
	controls = regexp.MustCompile(`\x1b\[(?:[0-9;:]*m|K)|\x1b\]8;[^\x07\x1b]*(?:\x07|\x1b\\)|\r+\n|[\x00-\x08\x0b-\x1f\x7f-\x{9f}]`)
)

// printable takes out what does something to a terminal other than colours.
// Names of functions and files can have any character.
func printable(text string) string {
	open := false
	text = controls.ReplaceAllStringFunc(strings.ToValidUTF8(text, "?"), func(s string) string {
		switch {
		case coloured.MatchString(s):
			open = s != "\x1b[m" && s != "\x1b[0m" && (open || s != "\x1b[K")
			return s
		case strings.HasSuffix(s, "\n"):
			return "\n"
		case len(s) > 2: // a link that gcc makes
			return ""
		}
		return "?"
	})
	if open {
		text += "\x1b[m"
	}
	return text
}
