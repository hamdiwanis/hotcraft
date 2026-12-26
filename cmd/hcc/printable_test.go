package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/control"
)

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"patched f(int), größe, 名\n\tnext":                         "patched f(int), größe, 名\n\tnext",
		"a\x1b]0;title\x07b":                                       "a?]0;title?b",
		"a\x1b[2J\x1b[31mb":                                        "a?[2J\x1b[31mb\x1b[m",
		"a\u009b2Jb\x9b2J\x7f\b":                                   "a?2Jb?2J??",
		"a.c:1:2: \x1b[01;31m\x1b[Kerror: \x1b[m\x1b[Kno":          "a.c:1:2: \x1b[01;31m\x1b[Kerror: \x1b[m\x1b[Kno",
		"\x1b[0;1;31merror: \x1b[0mno":                             "\x1b[0;1;31merror: \x1b[0mno",
		"int a;\r\nint b;\rc":                                      "int a;\nint b;?c",
		"[\x1b]8;;https://gcc.gnu.org/x\x1b\\-Wall\x1b]8;;\x1b\\]": "[-Wall]",
		"[\x1b]8;;https://gcc.gnu.org/x\x07-Wall\x1b]8;;\x07]":     "[-Wall]",
	} {
		if got := printable(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// TestControlCharacters looks at all that prints names.
func TestControlCharacters(t *testing.T) {
	const bad = "f\x1b]0;title\x07"
	var b bytes.Buffer
	was, before := messages, kept
	messages, kept = &b, &b
	defer func() { messages, kept = was, before }()
	(&runner{}).say("✓", "patched %s", bad)
	printRan(&b, "/", []control.Function{{Name: bad, File: "/" + bad, Line: 1}}, false)
	b.WriteString(describe(control.Status{Program: bad, Args: []string{bad}, Name: bad, Patched: []control.Function{{Name: bad}}, Last: &control.Event{Event: "refused", Message: bad}}))
	if got := b.String(); strings.ContainsAny(got, "\x1b\x07") || strings.Count(got, "f?]0;title?") < 8 {
		t.Errorf("%q", got)
	}
}
