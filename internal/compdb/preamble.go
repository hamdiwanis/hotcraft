package compdb

import (
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// Preamble returns the start of a source file, up to its last include. Only
// comments, blank lines and directives come before that, and no #if is left
// open. It is empty if the file doesn't start with an include.
func Preamble(src string) string {
	end, at, depth := 0, 0, 0
	comment, include := false, false
	for at < len(src) {
		line := src[at:]
		if i := strings.IndexByte(line, '\n'); i >= 0 {
			line = line[:i+1]
		} else {
			break // a last line without its end
		}
		at += len(line)
		s := strings.TrimSpace(line)
		if !comment {
			switch {
			case s == "" || strings.HasPrefix(s, "//"):
				if strings.HasSuffix(s, "\\") {
					return src[:end] // the comment goes on; not worth following
				}
				continue
			case strings.HasPrefix(s, "/*"):
				comment, s = true, s[2:]
			case strings.HasPrefix(s, "#"):
				for strings.HasSuffix(strings.TrimRight(line, "\r\n"), "\\") {
					i := strings.IndexByte(src[at:], '\n')
					if i < 0 {
						return src[:end]
					}
					line = src[at : at+i+1]
					s += line
					at += len(line)
				}
				if i := strings.LastIndex(s, "/*"); i >= 0 && !strings.Contains(s[i:], "*/") {
					return src[:end]
				}
				word := strings.TrimSpace(s[1:])
				if i := strings.IndexFunc(word, func(r rune) bool { return r < 'a' || r > 'z' }); i >= 0 {
					word = word[:i]
				}
				switch word {
				case "if", "ifdef", "ifndef":
					depth++
				case "endif":
					depth--
				case "include":
					include = true
				}
				if depth == 0 && include {
					end, include = at, false
				}
				continue
			default:
				return src[:end]
			}
		}
		if i := strings.Index(s, "*/"); i >= 0 {
			if comment = false; strings.TrimSpace(s[i+2:]) != "" {
				return src[:end] // code after the comment
			}
		}
	}
	return src[:end]
}

// Header returns the preamble as a header file.
func (e *Entry) Header(preamble string) string { return e.line() + preamble }

// Rest returns the source without its preamble. The lines keep their numbers,
// and errors and debug information name the original file.
func (e *Entry) Rest(src, preamble string) string {
	return e.line() + strings.Repeat("\n", strings.Count(preamble, "\n")) + src[len(preamble):]
}

func (e *Entry) line() string { return "#line 1 " + strconv.Quote(e.Source) + "\n" }

// Precompilable reports whether the entry's command leaves room for a
// precompiled header: there can be only one, and it comes first.
func (e *Entry) Precompilable() bool {
	return !slices.ContainsFunc(e.Args, func(a string) bool {
		return a == "-x" || a == "-Xclang" || strings.HasPrefix(a, "-include") || strings.HasPrefix(a, "-imacros") || strings.HasPrefix(a, "-fmodule")
	})
}

// Compiler returns the start of the command: the compiler, after a wrapper
// such as ccache if there is one.
func (e *Entry) Compiler() []string {
	i := slices.IndexFunc(e.Args, func(a string) bool { return strings.HasPrefix(a, "-") || e.isSource(a) })
	return e.Args[:max(i, 1)]
}

// HeaderName is what the preamble's file has to be called.
func (e *Entry) HeaderName() string {
	if filepath.Ext(e.Source) == ".c" {
		return "hotcraft-preamble.h"
	}
	return "hotcraft-preamble.hpp"
}

// Precompile returns the command that precompiles header, and the file it
// makes.
func (e *Entry) Precompile(header, deps string, clang bool) (args []string, out string) {
	args = e.quote(e.flags())
	lang := "c++-header"
	if filepath.Ext(header) == ".h" {
		lang = "c-header"
	}
	out = header + ".gch"
	if clang {
		out = header + ".pch"
		args = append(args, "-fpch-instantiate-templates")
	}
	return append(args, "-MD", "-MF", deps, "-x", lang, header, "-o", out), out
}

// CommandWith is Command for src, the rest of the entry's file, with a
// precompiled header.
func (e *Entry) CommandWith(header, src, out, deps string, clang bool) []string {
	args := e.quote(e.flags())
	if clang {
		args = append(args, "-include-pch", header+".pch")
	} else {
		args = append(args, "-include", header) // gcc finds the .gch next to it
	}
	args = append(args, "-fdebug-prefix-map="+filepath.Dir(src)+"="+filepath.Dir(e.Source))
	return append(args, "-MD", "-MF", deps, "-c", src, "-o", out)
}

// quote makes includes with quotes work from another folder. They look in the
// source's own folder first.
func (e *Entry) quote(args []string) []string {
	return slices.Insert(args, len(e.Compiler()), "-iquote", filepath.Dir(e.Source))
}

// IgnorePCH has the compiler read the project's headers instead of precompiled
// ones. Those are as old as the last build, and gcc doesn't say so.
func (e *Entry) IgnorePCH(clang bool) {
	e.last = []string{"-Wno-invalid-pch"}
	if !clang && runtime.GOARCH == "amd64" {
		e.last = append(e.last, "-mlarge-data-threshold=65534") // no effect, but gcc takes none made without it
	}
	at := func(a string) int {
		for i := 0; i+3 < len(e.Args); i++ {
			if e.Args[i] == "-Xclang" && e.Args[i+1] == a && e.Args[i+2] == "-Xclang" {
				return i
			}
		}
		return -1
	}
	if i := at("-include-pch"); i >= 0 && at("-include") >= 0 { // CMake gives both
		e.Args = slices.Delete(slices.Clone(e.Args), i, i+4)
	}
}
