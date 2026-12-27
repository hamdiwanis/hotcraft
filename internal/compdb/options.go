package compdb

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// For returns an entry that compiles another source the way this one is. Its
// object file is a guess.
func (e *Entry) For(source string) Entry {
	out := Entry{Dir: e.Dir, Source: source, Args: append(e.options(), source), PCH: e.PCH, sums: e.sums, modules: modules{Modular: e.Modular}}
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

var passes = []string{"-Xclang", "-Xpreprocessor", "-Xassembler", "-Xlinker", "-mllvm"}

var spelled = map[string]string{"--language": "-x", "--output": "-o", "--compile": "-c", "--preprocess": "-E", "--assemble": "-S",
	"--dependencies": "-M", "--user-dependencies": "-MM", "--include": "-include", "--imacros": "-imacros",
	"--include-directory": "-I", "--include-directory-after": "-idirafter", "--define-macro": "-D", "--undefine-macro": "-U",
	"--optimize": "-O", "--debug": "-g"}

// Plainly gives options that can be written in several ways the one that the rest
// of this package looks for: -xc++, --language=c++ and --language c++ are -x c++.
func Plainly(args []string) (out []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if slices.Contains(passes, a) && i+1 < len(args) {
			i++
			out = append(out, a, args[i])
			continue
		}
		if list, ok := strings.CutPrefix(a, "-Wp,"); ok {
			for _, o := range strings.Split(list, ",") {
				out = append(out, "-Xpreprocessor", o)
			}
			continue
		}
		if name, value, _ := strings.Cut(a, "="); spelled[name] != "" {
			a = spelled[name] + value
		}
		for _, o := range []string{"-x", "-include", "-imacros"} {
			value, ok := strings.CutPrefix(a, o)
			if ok && value != "" && value[0] != '-' && (o != "-x" || value[0] >= 'a') { // not -include-pch, nor -xAVX of icx
				out, a = append(out, o), value
				break
			}
		}
		out = append(out, a)
	}
	return out
}

var cxx = regexp.MustCompile(`^[^=]*(\+\+|cxx|icpx)`)

// language returns the one that the compiler takes the source for.
func (e *Entry) language() string {
	if lang := e.asked(); lang != "" {
		return lang
	}
	if filepath.Ext(e.Source) != ".c" || slices.ContainsFunc(e.Compiler(), func(a string) bool { return cxx.MatchString(filepath.Base(a)) }) {
		return "c++"
	}
	return "c"
}

// asked returns the language that -x gives the source, or "". Behind the source,
// it doesn't count for it.
func (e *Entry) asked() (lang string) {
	for i := 1; i < len(e.Args); i++ {
		a := e.Args[i]
		if e.isSource(a) {
			break
		}
		if i+1 < len(e.Args) && (a == "-x" || slices.Contains(passes, a)) {
			if i++; a == "-x" {
				lang = strings.TrimPrefix(e.Args[i], "none")
			}
		}
	}
	return lang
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
	if other := e.others(old); len(other) > 0 {
		for _, path := range other {
			options = append(options, filepath.Base(path))
		}
		return options, false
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
