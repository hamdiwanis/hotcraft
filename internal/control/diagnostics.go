package control

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Diagnostic is one message of a compiler. Lines and columns start at 1. The
// column is as the compiler counts, or 0.
type Diagnostic struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Column   int    `json:"column,omitempty"`
	Severity string `json:"severity"` // error, warning or note
	Message  string `json:"message"`
}

var (
	diagnostic = regexp.MustCompile(`^(.+?):(\d+):(?:(\d+):)? (error|fatal error|internal compiler error|sorry, unimplemented|warning|note): (.*)$`)
	colour     = regexp.MustCompile(`\x1b\[[0-9;]*[mK]`)
)

// Diagnostics reads the output of gcc or clang. A relative file name counts
// from the first of the folders that has it. Without one, the message is left
// out: it would point to the wrong place.
func Diagnostics(output string, dirs ...string) []Diagnostic {
	var out []Diagnostic
	for l := range strings.Lines(colour.ReplaceAllString(output, "")) {
		m := diagnostic.FindStringSubmatch(strings.TrimRight(l, "\r\n"))
		if m == nil {
			continue
		}
		d := Diagnostic{File: find(m[1], dirs), Severity: m[4], Message: m[5]}
		if d.Severity != "warning" && d.Severity != "note" {
			d.Severity = "error"
		}
		d.Line, _ = strconv.Atoi(m[2])
		d.Column, _ = strconv.Atoi(m[3])
		if d.File != "" && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

func find(name string, dirs []string) string {
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	for _, d := range dirs {
		if p, err := filepath.Abs(filepath.Join(d, name)); err == nil {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}
