package compdb

import (
	"path/filepath"
	"slices"
	"strings"
)

// For returns an entry that compiles another source the way this one is. Its
// object file is a guess.
func (e *Entry) For(source string) Entry {
	out := Entry{Dir: e.Dir, Source: source, Args: append(e.options(), source), PCH: e.PCH, modules: modules{Modular: e.Modular}}
	dir, object := filepath.Split(e.Object())
	from, err := filepath.Rel(filepath.Dir(e.Source), filepath.Dir(source))
	if object == "" || err != nil {
		return out
	}
	was, is := filepath.Base(e.Source), filepath.Base(source)
	for _, cut := range []string{"", filepath.Ext(was)} {
		if rest, ok := strings.CutPrefix(object, strings.TrimSuffix(was, cut)); ok {
			if cut != "" {
				is = strings.TrimSuffix(is, filepath.Ext(is))
			}
			out.Args = append(out.Args, "-o", filepath.Join(dir, from, is+rest))
			break
		}
	}
	return out
}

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

// Changed returns the options that only one of two commands has. They are
// harmless if they do no more than an edit of the source could: code that was
// compiled with either then fits in one program.
func (e *Entry) Changed(old *Entry) (options []string, harmless bool) {
	was, is := words(old.options()), words(e.options())
	for _, l := range [][2][]string{{is, was}, {was, is}} {
		for _, w := range l[0] {
			if !slices.Contains(l[1], w) && !slices.Contains(options, w) {
				options = append(options, w)
			}
		}
	}
	return options, slices.Equal(slices.DeleteFunc(was, edit), slices.DeleteFunc(is, edit))
}

var (
	short = []string{"-I", "-D", "-U", "-F"}
	long  = []string{"-include", "-imacros", "-isystem", "-iquote", "-idirafter", "-isysroot", "-x", "-arch", "-target", "-Xclang", "-Xpreprocessor"}
)

// words joins each option with its argument.
func words(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		w := args[i]
		if i+1 < len(args) {
			switch {
			case slices.Contains(short, w):
				i++
				w += args[i]
			case slices.Contains(long, w):
				i++
				w += " " + args[i]
			}
		}
		out = append(out, w)
	}
	return out
}

func edit(word string) bool {
	if strings.HasPrefix(word, "-Wa,") || strings.HasPrefix(word, "-Wp,") {
		return false
	}
	return word == "-w" || word == "-pipe" || slices.ContainsFunc([]string{"-I", "-D", "-U", "-W", "-g", "-include ", "-imacros ", "-isystem", "-iquote", "-idirafter", "-pedantic", "-fdiagnostics-", "-fcolor-diagnostics", "-fno-color-diagnostics"},
		func(p string) bool { return strings.HasPrefix(word, p) })
}
