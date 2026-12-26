// Package compdb reads compile_commands.json and turns the command for a
// source file into one that compiles it for hotcraft.
package compdb

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/trust"
)

type Entry struct {
	Dir    string
	Source string // absolute
	Args   []string

	Product string // what the build made from the source, if it was recorded
	PCH     string // a header that the project precompiles and includes first
	Root    string // set for a copy of the project's folders
	Exact   bool   // compile it as the build does, which can't be patched in
	Unsplit bool   // also without a section for each function

	modules
}

// AsBuilt returns the entry without the options that hotcraft adds for its
// patches.
func (e Entry) AsBuilt() Entry {
	e.Exact = true
	return e
}

// Repeats reports whether hotcraft's compile can give the code of the build.
func (e *Entry) Repeats() bool {
	return !slices.ContainsFunc(e.Args, func(a string) bool {
		return counts.MatchString(a) || a == "-flto" || strings.HasPrefix(a, "-flto=") || moved.MatchString(a)
	})
}

// Path returns the file that Load reads.
func Path(dir string) string {
	if filepath.Ext(dir) == ".json" {
		return dir
	}
	return filepath.Join(dir, "compile_commands.json")
}

func Load(dir string) ([]Entry, error) {
	all, err := All(dir)
	headers := Headers{}
	all = slices.DeleteFunc(all, func(e Entry) bool { return headers.add(e) || Language(e.Source) != "" })
	Resolve(all, headers)
	return all, err
}

// All returns the commands as the project has them.
func All(dir string) ([]Entry, error) {
	path := Path(dir)
	b, err := trust.Read(path)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Directory string
		File      string
		Command   string
		Arguments []string
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var out []Entry
	l := links{}
	for _, r := range raw {
		e := Entry{Dir: r.Directory, Source: r.File, Args: r.Arguments}
		if len(e.Args) == 0 {
			if e.Args, err = Split(r.Command); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", path, r.File, err)
			}
		}
		if len(e.Args) == 0 {
			return nil, fmt.Errorf("%s: no command for %s", path, r.File)
		}
		e.Source = l.path(e.Dir, e.Source)
		e.Respond()
		out = append(out, e)
	}
	return out, nil
}

// Object returns the object file that the project's own build makes from the
// source, or "" if the command doesn't say.
func (e *Entry) Object() string {
	for i, a := range e.Args {
		out, ok := strings.CutPrefix(a, "-o")
		if ok && out == "" && i+1 < len(e.Args) {
			out = e.Args[i+1]
		}
		if ok && strings.HasSuffix(out, ".o") {
			if !filepath.IsAbs(out) {
				out = filepath.Join(e.Dir, out)
			}
			return out
		}
	}
	return ""
}

// Splits reports whether the debug information goes to a file of its own.
func (e *Entry) Splits() bool {
	debug, split := false, false
	for _, a := range e.Args {
		switch {
		case strings.HasPrefix(a, "-gsplit-dwarf"):
			split = true
		case a == "-gno-split-dwarf":
			split = false
		case debugs.MatchString(a):
			debug = !strings.HasSuffix(a, "0")
		}
	}
	return debug && split
}

var debugs = regexp.MustCompile(`^-g(gdb|lldb)?[0-3]?$|^-gdwarf(-[2-5])?$`)

// Made is the object file, or the library or program if one command makes that.
func (e *Entry) Made() string { return cmp.Or(e.Product, e.Object()) }

var level = regexp.MustCompile(`^-O(\d*|[sgz]|fast)$`) // not -ObjC

// moved matches options with which code depends on its place in the object file,
// or the linker rewrites it in a way that hotcraft doesn't know.
var moved = regexp.MustCompile(`^(-Wa,.*)?-m(branches-within-32B-boundaries|align-branch|tls-dialect=gnu2)`)

// counts matches options that count calls, with code that runs at startup and
// at exit. New code isn't counted.
var counts = regexp.MustCompile(`^(--?coverage|-f(profile-arcs|(test|condition|path)-coverage|coverage-(mapping|mcdc)|(cs-)?profile-(instr-)?generate(=.*)?))$`)

// Optimised returns the option that has the compiler optimise the source, or
// "" if it doesn't.
func (e *Entry) Optimised() string {
	last := "-O0"
	for _, a := range e.Args {
		if level.MatchString(a) {
			last = a
		}
	}
	if last == "-O0" {
		return ""
	}
	return last
}

func (e *Entry) Key() string {
	return fmt.Sprintf("%q", append([]string{e.Dir, e.Source, e.Product, e.PCH, e.hash}, e.Args...))
}

// Alike reports whether two entries compile the same file in the same way.
func (e *Entry) Alike(o Entry) bool {
	return e.Source == o.Source && e.Dir == o.Dir && e.PCH == o.PCH && e.hash == o.hash && slices.Equal(e.flags(), o.flags())
}

// Unoptimised returns an entry that compiles the same file without
// optimisation.
func (e Entry) Unoptimised() Entry {
	e.Args = append(slices.Clone(e.Args), "-O0")
	if slices.ContainsFunc(e.Args, func(a string) bool { return strings.HasPrefix(strings.TrimPrefix(a, "-Wp,"), "-D_FORTIFY_SOURCE") }) {
		e.Args = append(e.Args, "-U_FORTIFY_SOURCE") // it only works with optimisation
	}
	return e
}

// Command returns the command that compiles the entry's file to out and
// writes its header list to deps.
func (e *Entry) Command(out, deps string) []string {
	return append(e.flags(), "-MD", "-MF", deps, "-c", e.source(), "-o", out)
}

// AllTypes makes a command describe also the classes whose constructors or first
// virtual function are in another file. By default, only that one does.
func (e *Entry) AllTypes(args []string, clang bool) []string {
	if e.Exact {
		return args
	}
	if clang {
		return append(args, "-fstandalone-debug")
	}
	if strings.Contains(e.headerLanguage(), "++") {
		return append(args, "-femit-class-debug-always")
	}
	return args
}

// Alone returns a command for people to run, which needs none of hotcraft's own files.
func (e *Entry) Alone(clang bool, more ...string) string {
	var first []string
	switch {
	case e.PCH != "" && clang: // without -Xclang it takes the project's precompiled file, which has other options
		first = []string{"-Xclang", "-include", "-Xclang", e.PCH}
	case e.PCH != "":
		first = []string{"-include", os.DevNull, "-include", e.PCH}
	case !clang && !e.Part:
		first = []string{"-include", os.DevNull}
	}
	args := append(e.flags(), "-c", e.source(), "-o", os.DevNull)
	return "cd " + Quote(e.Dir) + " && " + Quote(slices.Insert(shown(args), len(e.Compiler()), append(first, more...)...)...)
}

// Macros returns the command that lists the macros that the compiler defines by
// itself: with hotcraft's own options, or as in the build.
func (e *Entry) Macros(own bool) []string {
	args := e.flags()
	if !own {
		args = e.options()
		for _, a := range e.Args {
			if counts.MatchString(a) {
				args = append(args, a)
			}
		}
	}
	const drop = "\x00"
	args = (&Entry{Args: args}).arguments(func(string, string) string { return drop })
	var out []string
	for _, a := range args {
		if option, ok := strings.CutSuffix(a, drop); ok && option == "" {
			out = out[:len(out)-1] // the option before it
		} else if !ok && !strings.Contains(a, "-prefix-map=") {
			out = append(out, a)
		}
	}
	return append(out, "-x", strings.TrimSuffix(e.headerLanguage(), "-header"), "-dM", "-E", os.DevNull)
}

// List returns the command that only writes the header list.
func (e *Entry) List(deps string) []string {
	return append(e.flags(), "-M", "-MF", deps, e.source())
}

func (e *Entry) Options() string { return "cd " + Quote(e.Dir) + " && " + Quote(shown(e.flags())...) }

// shown leaves out the values that env gives to variables, as one may be a secret.
func shown(args []string) []string {
	env := slices.IndexFunc(args, func(a string) bool { return filepath.Base(a) == "env" })
	if env < 0 || env > 0 && args[env-1] != "-E" { // as in cmake -E env
		return args
	}
	args = slices.Clone(args)
	for i := env + 1; i < len(args); i++ {
		name, _, ok := strings.Cut(args[i], "=")
		switch {
		case args[i] == "-u":
			i++
		case strings.HasPrefix(args[i], "-"):
		case !ok:
			return args
		default:
			args[i] = name + "=…"
		}
	}
	return args
}

// Assembly returns the command that compiles the entry's file to x86-64
// assembly, with more options.
func (e *Entry) Assembly(out string, options []string) []string {
	return append(append(e.flags(), options...), "-w", "-S", e.source(), "-o", out)
}

// Preprocess returns the command that only preprocesses the file.
func (e *Entry) Preprocess(out string) []string {
	return append(e.flags(), "-E", e.source(), "-o", out)
}

// CommandFor returns the command for a changed copy of a preprocessed C++
// file.
func (e *Entry) CommandFor(src, out string) []string {
	args := e.flags()
	for i := 0; i < len(args); i++ {
		if args[i] == "-include" || args[i] == "-imacros" {
			args = slices.Delete(args, i, min(i+2, len(args)))
			i--
		}
	}
	return append(args, "-w", "-fpermissive", "-x", "c++-cpp-output", "-c", src, "-o", out)
}

// options is the command without the source and what it writes.
func (e *Entry) options() []string {
	args := slices.Clone(e.Args[:1])
	all := Quiet(e.Args[1:])
	for i := 0; i < len(all); i++ {
		a := all[i]
		switch a {
		case "-o":
			i++
			continue
		case "-c", "-M", "-MM":
			continue
		case "-fdebug-types-section": // hides types from hotcraft, like -gsplit-dwarf
			continue
		}
		if !strings.HasPrefix(a, "-") && e.isSource(a) || strings.HasPrefix(a, "-o") || strings.HasPrefix(a, "-gsplit-dwarf") || counts.MatchString(a) {
			continue
		}
		args = append(args, a)
	}
	return args
}

func (e *Entry) flags() []string {
	args := append(e.profiled(e.options()), "-g", "-fno-lto")
	if e.Unsplit {
		return args
	}
	args = append(args, "-ffunction-sections", "-fdata-sections")
	if e.Optimised() != "" || e.Exact {
		return args // anything else might change what the compiler inlines
	}
	args = append(args, "-fno-inline", "-fno-jump-tables")
	if runtime.GOOS == "linux" {
		// Everything outside the file is reached through a pointer, so it
		// may be anywhere. Only this model of thread-locals also works in a
		// library that is loaded later.
		model := "global-dynamic"
		if runtime.GOARCH != "amd64" {
			model = "initial-exec"
		}
		args = append(args, "-fPIC", "-ftls-model="+model)
		if runtime.GOARCH == "arm64" {
			// Atomic operations in place: a program has only those of the
			// compiler's functions for them that it uses itself.
			args = append(args, "-mno-outline-atomics")
		}
	}
	return args
}

// Alters reports whether hotcraft compiles an entry with -fPIC, and the build
// doesn't. gcc then expects that another library has the file's functions too,
// and so knows less about them than it did in the build.
func (e *Entry) Alters() bool {
	if runtime.GOOS != "linux" || e.Optimised() != "" {
		return false
	}
	pic := false
	for _, a := range e.Args {
		switch a {
		case "-fPIC", "-fpic":
			pic = true
		case "-fPIE", "-fpie", "-fno-PIC", "-fno-pic", "-fno-PIE", "-fno-pie":
			pic = false
		}
	}
	return !pic
}

// source is the file's name as the build gives it: __FILE__ has it.
func (e *Entry) source() string {
	for i, a := range e.Args {
		if i > 0 && !strings.HasPrefix(a, "-") && e.isSource(a) && filepath.Join(e.Dir, a) == e.Source {
			return a
		}
	}
	return e.Source
}

func (e *Entry) Name() string { return e.source() }

func (e *Entry) isSource(a string) bool {
	return filepath.Base(a) == filepath.Base(e.Source) && links{}.path(e.Dir, a) == e.Source
}

var unquote = strings.NewReplacer("\x00", " ", `\#`, "#", `\:`, ":", "$$", "$")

// Deps reads a header list written by -MD.
func Deps(path, dir string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	s := string(b)
	if i := strings.Index(s, ": "); i >= 0 {
		s = s[i+2:]
	}
	s = strings.ReplaceAll(s, "\\\n", " ")
	s = strings.ReplaceAll(s, "\\ ", "\x00")
	var out []string
	l := links{}
	for _, f := range strings.Fields(s) {
		out = append(out, l.path(dir, unquote.Replace(f)))
	}
	return out
}

var plain = regexp.MustCompile(`^[\w./+=,:@%-]+$`)

func Quote(args ...string) string {
	out := slices.Clone(args)
	for i, a := range out {
		if !plain.MatchString(a) {
			out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(out, " ")
}

// split breaks a command line into words the way a POSIX shell does, without
// any expansion.
func split(s string) ([]string, error) {
	var out []string
	var w strings.Builder
	in, quote := false, byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote == '\'' && c != '\'', quote == '"' && c != '"' && c != '\\':
			w.WriteByte(c)
		case quote != 0 && c == quote:
			quote = 0
		case c == '\\' && i+1 < len(s):
			i++
			if quote == '"' && !strings.ContainsRune("\"\\$`", rune(s[i])) {
				w.WriteByte('\\')
			}
			w.WriteByte(s[i])
			in = true
		case c == '\'' || c == '"':
			quote, in = c, true
		case c == ' ' || c == '\t' || c == '\n':
			if in {
				out = append(out, w.String())
				w.Reset()
				in = false
			}
		default:
			w.WriteByte(c)
			in = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unclosed quote in %q", s)
	}
	if in {
		out = append(out, w.String())
	}
	return out, nil
}
