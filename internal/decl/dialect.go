package decl

import "path/filepath"

// Dialect returns "C" or "C++" for a source, and "" for any other file.
func Dialect(path string) string {
	switch filepath.Ext(path) {
	case ".c":
		return "C"
	case ".cc", ".cpp", ".cxx", ".c++", ".C":
		return "C++"
	}
	return ""
}
