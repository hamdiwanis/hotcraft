package compdb

import (
	"slices"
	"strings"
)

// Named returns the names of the files that a text includes or looks for,
// each after its quote or <. whole is false if a macro has such a name.
func Named(text []byte) (names []string, whole bool) {
	list, whole, _ := includes(text)
	for _, i := range list {
		n := "<" + i.path
		if i.quoted {
			n = `"` + i.path
		}
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names, whole
}

// ByMacro reports whether the only names that Named can't tell are those of files that
// macros include.
func ByMacro(text []byte) bool {
	_, whole, macros := includes(text)
	return !whole && macros
}

// Search returns the folders that the command names for headers, two that every
// compiler knows, and the headers that it includes itself, as Named does.
func (e *Entry) Search() (folders, names []string) {
	for _, n := range e.values("-include", "-imacros") {
		names = append(names, `"`+n)
	}
	return append(e.HeaderFolders(), "/usr/local/include", "/usr/include"), names
}

// HeaderFolders returns the folders of the command, in the order in which a compiler
// looks into them for a header in quotes.
func (e *Entry) HeaderFolders() []string { return e.folders("-iquote", "-I", "-isystem", "-idirafter") }

func (e *Entry) folders(options ...string) (out []string) {
	for _, o := range options {
		for _, d := range e.values(o) {
			out = append(out, e.abs(d))
		}
	}
	return out
}

// Plain reports whether the result only depends on the command and on what the
// source includes.
func (e *Entry) Plain() bool {
	return !e.Modular && !slices.ContainsFunc(e.Args, func(a string) bool {
		return strings.HasPrefix(a, "@") || strings.HasPrefix(a, "-fprofile") || strings.HasPrefix(a, "-fauto-profile") || strings.HasPrefix(a, "-fbranch-prob") ||
			strings.HasPrefix(a, "-fmodule") || strings.HasPrefix(a, "-fprebuilt-module") || strings.HasPrefix(a, "-fplugin") || a == "-load"
	})
}
