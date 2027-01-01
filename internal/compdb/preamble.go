package compdb

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var unity = regexp.MustCompile(`["<][^">]*\.(c|cc|cp|cxx|cpp|CPP|c\+\+|C)[">]`)

var unityFile = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*include[ \t]*"[^"\n]*\.(c|cc|cp|cxx|cpp|CPP|c\+\+|C)"`)

// Unity reports whether a file includes sources.
func Unity(src []byte) bool { return unityFile.Match(src) }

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
				case "pragma":
					if !harmless.MatchString(s) {
						return src[:end] // compilers may forget it at the end of a precompiled header
					}
				case "include":
					if unity.MatchString(s) {
						return src[:end] // a save of that source would make the header stale
					}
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

var harmless = regexp.MustCompile(`^#\s*pragma\s+(once|(GCC|clang)\s+diagnostic|mark|region|endregion|warning)\b`)

var pragma = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*pragma[ \t]+(.*)$`)

// Open returns the pragmas in a preprocessed header that still count after its
// end: a compiler may forget them there.
func Open(text []byte) string {
	open := map[string][]string{}
	for _, m := range pragma.FindAllSubmatch(text, -1) {
		line := strings.TrimSpace(string(m[1]))
		word, rest, _ := strings.Cut(strings.ReplaceAll(line, "(", " ("), " ")
		if word == "GCC" || word == "clang" {
			word, rest, _ = strings.Cut(strings.TrimSpace(rest), " ")
		}
		push, pop := strings.Contains(rest, "push"), strings.Contains(rest, "pop")
		kind := word
		switch word {
		case "pack":
			if !push && !pop {
				open[word] = slices.DeleteFunc(open[word], func(o string) bool { return !strings.Contains(o, "push") })
				if strings.Trim(rest, "() \t") == "" {
					continue
				}
			}
		case "visibility":
		case "attribute":
		case "push_options", "pop_options":
			push, pop, kind = word[1] == 'u', word[1] == 'o', "options"
		case "push_macro", "pop_macro":
			push, pop, kind = word[1] == 'u', word[1] == 'o', "macro"+rest
		case "target", "optimize":
			kind = "options"
		case "scalar_storage_order":
			if strings.Contains(rest, "default") {
				delete(open, word)
				continue
			}
		case "redefine_extname", "section":
		default:
			continue
		}
		if !pop {
			open[kind] = append(open[kind], line)
			continue
		}
		for n := len(open[kind]) - 1; n >= 0; n-- {
			was := open[kind][n]
			open[kind] = open[kind][:n]
			if strings.Contains(was, "push") {
				break
			}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(open)) {
		if n := len(open[k]); n > 0 {
			return "#pragma " + open[k][n-1]
		}
	}
	return ""
}

// Header returns the preamble as a header file.
func (e *Entry) Header(preamble string) string { return e.line() + preamble }

// Rest returns the source without its preamble. The lines keep their numbers,
// and errors and debug information name the original file.
func (e *Entry) Rest(src, preamble string) string {
	return e.line() + strings.Repeat("\n", strings.Count(preamble, "\n")) + src[len(preamble):]
}

func (e *Entry) line() string { return "#line 1 " + strconv.Quote(e.source()) + "\n" }

// Precompilable reports whether the entry's command leaves room for a
// precompiled header: there can be only one, and it comes first.
func (e *Entry) Precompilable() bool {
	return e.PCH == "" && !e.Modular && e.asked() == "" && !slices.ContainsFunc(e.Args, func(a string) bool {
		return a == "-Xclang" || strings.HasPrefix(a, "-include") || strings.HasPrefix(a, "-imacros") || strings.HasPrefix(a, "-fmodule")
	})
}

// Compiler returns the start of the command: the compiler, after env and a
// wrapper such as ccache if there is one.
func (e *Entry) Compiler() []string {
	from := 1
	if filepath.Base(e.Args[0]) == "env" {
		for from+1 < len(e.Args) && e.Args[from] == "-u" {
			from += 2
		}
	}
	i := slices.IndexFunc(e.Args[from:], func(a string) bool { return strings.HasPrefix(a, "-") || strings.HasPrefix(a, "@") || e.isSource(a) })
	return e.Args[:from+max(i, 0)]
}

// HeaderName is what the preamble's file has to be called.
func (e *Entry) HeaderName() string {
	if e.language() == "c" {
		return "hotcraft-preamble.h"
	}
	return "hotcraft-preamble.hpp"
}

// Precompile returns the command that precompiles header, and the file it
// makes.
func (e *Entry) Precompile(header, deps string, clang bool) (args []string, out string) {
	return e.precompile(e.quote(e.flags(), clang), header, deps, clang)
}

// Expand returns the command that only preprocesses header.
func (e *Entry) Expand(header, out string, clang bool) []string {
	return append(e.quote(e.flags(), clang), "-E", "-x", e.language()+"-header", header, "-o", out)
}

// ExpandWith is Expand for the whole file, as CommandWith compiles it.
func (e *Entry) ExpandWith(header, src, out string, clang bool) []string {
	args := e.CommandWith(header, src, out, os.DevNull, clang)
	args[slices.Index(args, "-c")] = "-E"
	return args
}

// SameTokens reports whether two preprocessed files give a compiler the same.
func SameTokens(a, b []byte) bool {
	next := func(text *[]byte) []byte {
		for {
			t := bytes.TrimLeft(*text, " \t\r\n\v\f")
			if *text = t; len(t) == 0 {
				return nil
			}
			if t[0] == '#' && len(t) > 2 && t[1] == ' ' && t[2] >= '0' && t[2] <= '9' {
				_, *text, _ = bytes.Cut(t, []byte("\n"))
				continue
			}
			n := bytes.IndexAny(t, " \t\r\n\v\f")
			if n < 0 {
				n = len(t)
			}
			*text = t[n:]
			return t[:n]
		}
	}
	for {
		x, y := next(&a), next(&b)
		if !bytes.Equal(x, y) {
			return false
		}
		if x == nil {
			return true
		}
	}
}

func (e *Entry) precompile(args []string, header, deps string, clang bool) ([]string, string) {
	out := header + ".gch"
	if clang {
		out = header + ".pch"
		args = append(args, "-fpch-instantiate-templates")
	}
	return append(args, "-MD", "-MF", deps, "-x", e.language()+"-header", header, "-o", out), out
}

// CommandWith is Command for src, the rest of the entry's file, with a
// precompiled header.
func (e *Entry) CommandWith(header, src, out, deps string, clang bool) []string {
	args := e.quote(e.flags(), clang)
	if clang {
		args = append(args, "-include-pch", header+".pch")
	} else {
		args = append(args, "-include", header) // gcc finds the .gch next to it
	}
	return e.from(args, src, out, deps)
}

// CommandFrom is Command for src, which has what the entry's file has.
func (e *Entry) CommandFrom(src, out, deps string, clang bool) []string {
	return e.from(e.quote(e.flags(), clang), src, out, deps)
}

func (e *Entry) from(args []string, src, out, deps string) []string {
	args = append(args, "-fdebug-prefix-map="+filepath.Dir(src)+"="+filepath.Dir(e.Source))
	return append(args, "-MD", "-MF", deps, "-c", src, "-o", out)
}

// quote makes includes with quotes work from another folder. They look in the
// source's own folder first.
func (e *Entry) quote(args []string, clang bool) []string {
	dir := filepath.Dir(e.source())
	more := []string{"-iquote", dir}
	if dir == "." && !clang {
		more = append(more, "-fmacro-prefix-map=./=") // __FILE__ has no ./ then
	}
	return slices.Insert(args, len(e.Compiler()), more...)
}
