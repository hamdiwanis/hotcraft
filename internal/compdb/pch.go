package compdb

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Headers has the header that each precompiled file is for.
type Headers map[string]string

func (h Headers) add(e Entry) bool {
	header := IsHeader(e.Source)
	out := e.Source + ".gch"
	for i, a := range e.Args {
		next := ""
		if i+1 < len(e.Args) {
			next = e.Args[i+1]
		}
		switch {
		case a == "-x":
			header = strings.HasSuffix(next, "-header")
		case strings.HasPrefix(a, "-x"):
			header = strings.HasSuffix(a, "-header")
		case a == "-o":
			out = next
		case strings.HasPrefix(a, "-o"):
			out = a[2:]
		}
	}
	if header {
		h[e.path(out)] = e.Source
	}
	return header
}

func (e *Entry) Precompiles() bool { return Headers{}.add(*e) }

func IsHeader(path string) bool {
	switch filepath.Ext(path) {
	case ".h", ".hh", ".hpp", ".hxx", ".H", ".h++", ".hp", ".tcc":
		return true
	}
	return false
}

func (e *Entry) path(name string) string {
	if !filepath.IsAbs(name) {
		name = filepath.Join(e.Dir, name)
	}
	return filepath.Clean(name)
}

// Resolve finds the headers and modules that the project's build compiles first.
func Resolve(entries []Entry, h Headers) {
	for i := range entries {
		entries[i].takePCH(h)
	}
	takeModules(entries)
}

// The project's precompiled file has other options, and the old text of a saved header.
func (e *Entry) takePCH(h Headers) {
	included := e.included()
	var used []given
	pch, header := "", ""
	for _, w := range included {
		if w.option == "-include-pch" {
			pch = e.path(w.value)
			used = append(used, w)
		}
	}
	for _, w := range included {
		if w.option != "-include" {
			continue
		}
		if made, of := e.precompiled(w.value, h); made != "" && (pch == "" || made == pch) {
			header = of
			used = append(used, w)
			break
		}
	}
	if header == "" && pch != "" {
		if header = h[pch]; header == "" {
			header = strings.TrimSuffix(pch, filepath.Ext(pch))
		}
	}
	if header == "" || !exists(header) {
		return
	}
	e.PCH = header
	var args []string
	for i, a := range e.Args {
		if !slices.ContainsFunc(used, func(w given) bool { return i >= w.from && i < w.to }) {
			args = append(args, a)
		}
	}
	e.Args = args
}

type given struct {
	option, value string
	from, to      int
}

func (e *Entry) included() (out []given) {
	for i := 0; i < len(e.Args); i++ {
		a, w := e.Args[i:], given{from: i, to: i + 2}
		if len(a) >= 4 && a[0] == "-Xclang" && a[2] == "-Xclang" {
			a, w.to = []string{a[1], a[3]}, i+4
		}
		if len(a) >= 2 && (a[0] == "-include" || a[0] == "-include-pch") {
			w.option, w.value = a[0], a[1]
			out = append(out, w)
			i = w.to - 1
		}
	}
	return out
}

func (e *Entry) precompiled(name string, h Headers) (made, header string) {
	dirs := []string{e.Dir}
	for i, a := range e.Args {
		for _, o := range []string{"-I", "-iquote", "-isystem"} {
			if d, ok := strings.CutPrefix(a, o); ok && d != "" {
				dirs = append(dirs, e.path(d))
			} else if ok && i+1 < len(e.Args) {
				dirs = append(dirs, e.path(e.Args[i+1]))
			}
		}
	}
	if filepath.IsAbs(name) {
		dirs = dirs[:1]
	}
	for _, d := range dirs {
		at := name
		if !filepath.IsAbs(name) {
			at = filepath.Join(d, name)
		}
		for _, ext := range []string{".pch", ".gch"} {
			made := at + ext
			if !exists(made) {
				continue
			}
			if exists(at) {
				return made, at
			} else if h[made] != "" {
				return made, h[made]
			}
		}
		if exists(at) {
			break
		}
	}
	return "", ""
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (e *Entry) After(empty string, args []string) []string {
	return slices.Insert(args, len(e.Compiler()), "-include", empty)
}

func (e *Entry) WithPCH(args []string, header string, clang bool) []string {
	if clang {
		return slices.Insert(args, len(e.Compiler()), "-include-pch", header+".pch")
	}
	return slices.Insert(args, len(e.Compiler()), "-include", header)
}

func (e *Entry) PrecompilePCH(header, deps string, clang bool) (args []string, out string) {
	return e.precompile(e.flags(), header, deps, clang)
}

func (e *Entry) SamePCH() string {
	return fmt.Sprintf("%q", append(e.flags(), e.Dir, e.PCH, e.headerLanguage()))
}

func (e *Entry) headerLanguage() string {
	lang := "c++"
	if filepath.Ext(e.Source) == ".c" {
		lang = "c"
	}
	for i, a := range e.Args {
		if a == "-x" && i+1 < len(e.Args) {
			lang = e.Args[i+1]
		}
	}
	return lang + "-header"
}
