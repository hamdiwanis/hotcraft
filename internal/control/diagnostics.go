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
// column counts bytes, and is 0 if it isn't known.
type Diagnostic struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Column   int    `json:"column,omitempty"`
	Severity string `json:"severity"` // error, warning or note
	Message  string `json:"message"`
}

var (
	diagnostic = regexp.MustCompile(`^(.+?):(\d+):(?:(\d+):)? (error|fatal error|internal compiler error|sorry, unimplemented|warning|note): (.*)$`)
	clang      = regexp.MustCompile(`(?m)^\d+ (warnings?|errors?)( and \d+ errors?)? generated\.\s*$`)
	colour     = regexp.MustCompile(`\x1b\[[0-9;]*[mK]`)
)

// Diagnostics reads the output of gcc or clang. A relative file name counts
// from the first of the folders that has it. Without one, the message is left
// out: it would point to the wrong place.
func Diagnostics(output string, dirs ...string) []Diagnostic {
	var out []Diagnostic
	sources := map[string][]string{}
	gcc := !clang.MatchString(output)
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
		if gcc && d.Column > 1 {
			if sources[d.File] == nil {
				b, _ := os.ReadFile(d.File)
				sources[d.File] = strings.Split(string(b), "\n")
			}
			if s := sources[d.File]; d.Line > 0 && d.Line <= len(s) {
				d.Column = bytesTo(s[d.Line-1], d.Column)
			}
		}
		if d.File != "" && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// bytesTo turns a column as gcc counts since version 11 into one that counts
// bytes: a tab reaches to the next multiple of 8, and a wide character takes
// two. A column inside a tab isn't from such a gcc, so it stays.
func bytesTo(line string, column int) int {
	at := 1
	for i, c := range line {
		if at == column {
			return i + 1
		}
		if at > column {
			return column
		}
		switch {
		case c == '\t':
			at += 8 - (at-1)%8
		case wide(c):
			at += 2
		default:
			at++
		}
	}
	if at == column {
		return len(line) + 1
	}
	return column
}

func wide(c rune) bool {
	return c >= 0x1100 && c <= 0x115f || c >= 0x2e80 && c <= 0xa4cf || c >= 0xac00 && c <= 0xd7a3 || c >= 0xf900 && c <= 0xfaff ||
		c >= 0xfe30 && c <= 0xfe6f || c >= 0xff00 && c <= 0xff60 || c >= 0xffe0 && c <= 0xffe6 || c >= 0x1f300 && c <= 0x1f64f ||
		c >= 0x1f900 && c <= 0x1f9ff || c >= 0x20000 && c <= 0x3fffd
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
