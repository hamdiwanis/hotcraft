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
	lang := e.asked()
	header := strings.HasSuffix(lang, "-header") || lang == "" && IsHeader(e.Source)
	out := e.Source + ".gch"
	for i, a := range e.Args {
		if o, ok := strings.CutPrefix(a, "-o"); ok {
			if out = o; o == "" && i+1 < len(e.Args) {
				out = e.Args[i+1]
			}
		}
	}
	if header {
		h[e.abs(out)] = e.Source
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

// Resolve finds the headers and modules that the project's build compiles first.
func Resolve(entries []Entry, h Headers) {
	for i := range entries {
		entries[i].takePCH(h)
	}
	takeModules(entries)
}

// The project's precompiled file has other options, and the old text of a saved header.
func (e *Entry) takePCH(h Headers) {
	included := including(e.Args, "-include", "-include-pch")
	var used []given
	pch, header, product := "", "", ""
	for _, w := range included {
		if w.option == "-include-pch" {
			pch = e.abs(w.value)
			used = append(used, w)
		}
	}
	for _, w := range included {
		if w.option != "-include" {
			continue
		}
		if made, of := e.precompiled(w.value, h); made != "" && (pch == "" || made == pch) {
			header, product = of, made
			used = append(used, w)
			break
		}
	}
	if header == "" && pch != "" {
		if header, product = h[pch], pch; header == "" {
			header = strings.TrimSuffix(pch, filepath.Ext(pch))
		}
	}
	if header == "" || !exists(header) {
		return
	}
	if e.PCH = header; h[product] != "" {
		e.PCHMade = product
	}
	slices.SortFunc(used, func(a, b given) int { return a.from - b.from })
	e.Args = without(e.Args, used)
}

func (e *Entry) precompiled(name string, h Headers) (made, header string) {
	dirs := append([]string{e.Dir}, e.HeaderFolders()...)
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
	return fmt.Sprintf("%q", append(e.flags(), e.Dir, e.PCH, e.language()))
}
