package compdb

import (
	"path/filepath"
	"slices"
)

// Language returns what a source is that hotcraft can't compile, or "".
func Language(source string) string {
	return map[string]string{".s": "assembly", ".S": "assembly", ".asm": "assembly", ".m": "Objective-C", ".mm": "Objective-C++"}[filepath.Ext(source)]
}

// Others returns the entries that Load leaves out.
func Others(dir string) ([]Entry, error) {
	all, err := load(dir)
	return slices.DeleteFunc(all, func(e Entry) bool { return Language(e.Source) == "" }), err
}
