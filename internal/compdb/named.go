package compdb

import (
	"bytes"
	"slices"
	"strings"
)

// Named returns the names of the files that a text includes or looks for,
// each after its quote or <. whole is false if a macro has such a name.
func Named(text []byte) (names []string, whole bool) {
	whole = true
	add := func(b []byte) {
		b = bytes.TrimLeft(b, " \t")
		if len(b) == 0 {
			return
		}
		end := byte('"')
		if b[0] == '<' {
			end = '>'
		}
		if i := bytes.IndexByte(b[1:], end); (b[0] == '<' || b[0] == '"') && i > 0 {
			if n := string(b[:i+1]); !slices.Contains(names, n) {
				names = append(names, n)
			}
		} else if b[0] == '_' || b[0]|0x20 >= 'a' && b[0]|0x20 <= 'z' {
			whole = false
		}
	}
	for line := range bytes.Lines(text) {
		for rest := line; ; {
			i := bytes.Index(rest, []byte("__has_"))
			if i < 0 {
				break
			}
			rest = rest[i+len("__has_"):]
			for _, w := range []string{"include_next", "include", "embed"} {
				if b, ok := bytes.CutPrefix(rest, []byte(w)); ok {
					if b, ok = bytes.CutPrefix(bytes.TrimLeft(b, " \t"), []byte("(")); ok {
						add(b)
					}
					break
				}
			}
		}
		b, ok := bytes.CutPrefix(bytes.TrimLeft(line, " \t"), []byte("#"))
		if !ok {
			continue
		}
		b = bytes.TrimLeft(b, " \t")
		for _, w := range []string{"include_next", "include", "import", "embed"} {
			if b, ok := bytes.CutPrefix(b, []byte(w)); ok {
				add(b)
				break
			}
		}
	}
	return names, whole
}

// Search returns the folders that the command names for headers, two that every
// compiler knows, and the headers that it includes itself, as Named does.
func (e *Entry) Search() (folders, names []string) {
	for _, n := range e.values("-include", "-imacros") {
		names = append(names, `"`+n)
	}
	for _, d := range e.values("-iquote", "-I", "-isystem", "-idirafter") {
		folders = append(folders, e.abs(d))
	}
	return append(folders, "/usr/local/include", "/usr/include"), names
}

// Plain reports whether the result only depends on the command and on what the
// source includes.
func (e *Entry) Plain() bool {
	return !slices.ContainsFunc(e.Args, func(a string) bool {
		return strings.HasPrefix(a, "@") || strings.HasPrefix(a, "-fprofile") || strings.HasPrefix(a, "-fauto-profile") || strings.HasPrefix(a, "-fbranch-prob") ||
			strings.HasPrefix(a, "-fmodule") || strings.HasPrefix(a, "-fprebuilt-module") || strings.HasPrefix(a, "-fplugin") || a == "-load"
	})
}
