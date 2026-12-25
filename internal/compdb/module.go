package compdb

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type Import struct {
	Name string
	From *Entry // that makes it, or nil if the project's commands don't
	File string // the project's compiled interface, if From is nil
}

type modules struct {
	Module  string // that others can import from this source, or ""
	Modular bool   // it may use modules
	Part    bool   // the source belongs to a module, and has to start with that
	Imports []Import

	lines string            // that declare and import modules in the source
	files map[string]string // the project's compiled interfaces, by module
	made  string            // the one that the command makes
	hash  string
}

var (
	declares = regexp.MustCompile(`(?m)^[ \t]*(export[ \t]+)?module[ \t]+([\w.]+)[ \t]*(:[ \t]*[\w.]+)?[ \t]*(?:\[\[.*\]\][ \t]*)?;`)
	imports  = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?import[ \t]+([\w.]+|:[ \t]*[\w.]+)[ \t]*(?:\[\[.*\]\][ \t]*)?;`)
)

// The project's compiled interfaces are for other options, and must stay as they are.
func takeModules(entries []Entry) {
	for i := range entries {
		entries[i].takeModule()
	}
	all := pointers(entries)
	resolveModules(all, all)
}

// Join finds the modules that an entry which isn't one of the others imports.
func (e *Entry) Join(others []Entry) {
	if e.Modular {
		e.takeModule()
		resolveModules([]*Entry{e}, append(pointers(others), e))
	}
}

func pointers(entries []Entry) (out []*Entry) {
	for i := range entries {
		out = append(out, &entries[i])
	}
	return out
}

func resolveModules(users, by []*Entry) {
	provider := func(user *Entry, name string) *Entry {
		var found []*Entry
		for _, e := range by {
			if e.Module != name {
				continue
			}
			if f := user.files[name]; f != "" && f == e.made {
				return e
			}
			found = append(found, e)
		}
		if len(found) != 1 {
			return nil
		}
		return found[0]
	}
	state := map[*Entry]int{}
	for _, e := range by {
		if e.hash != "" {
			state[e] = 2
		}
	}
	var visit func(e *Entry)
	visit = func(e *Entry) {
		state[e] = 1
		h := sha256.New()
		fmt.Fprintf(h, "%q", append(e.flags(), e.Dir, e.Source, e.PCH, e.lines))
		for i := range e.Imports {
			m := &e.Imports[i]
			if m.From = provider(e, m.Name); m.From == nil {
				m.File = e.files[m.Name]
				if f := e.path("gcm.cache/" + strings.ReplaceAll(m.Name, ":", "-") + ".gcm"); m.File == "" && exists(f) {
					m.File = f
				}
				continue
			}
			if state[m.From] == 0 {
				visit(m.From)
			}
			if state[m.From] == 1 {
				m.From = nil // they import each other, which the compiler refuses
				continue
			}
			fmt.Fprintf(h, "%s %s", m.Name, m.From.hash)
		}
		e.hash = fmt.Sprintf("%x", h.Sum(nil))
		state[e] = 2
	}
	for _, e := range users {
		if e.Modular && state[e] == 0 {
			visit(e)
		}
	}
}

// Relink has imports point at the entries of a list that was put together from others.
func Relink(entries []Entry) {
	by := map[string]*Entry{}
	for i := range entries {
		by[entries[i].Key()] = &entries[i]
	}
	for _, e := range entries {
		for i, m := range e.Imports {
			if m.From != nil {
				e.Imports[i].From = by[m.From.Key()]
			}
		}
	}
}

// needs returns the entries whose modules this one imports, also through others.
func (e *Entry) needs() (out []*Entry) {
	var add func(e *Entry)
	add = func(e *Entry) {
		for _, m := range e.Imports {
			if m.From != nil && !slices.Contains(out, m.From) {
				out = append(out, m.From)
				add(m.From)
			}
		}
	}
	add(e)
	return out
}

// Folders returns those that the entry's compiles run in.
func (e *Entry) Folders() []string {
	out := []string{e.Dir}
	for _, m := range e.needs() {
		out = append(out, m.Dir)
	}
	return out
}

func (e *Entry) takeModule() {
	e.files = map[string]string{}
	var args []string
	early := -1
	for _, a := range e.Args {
		option, value, _ := strings.Cut(a, "=")
		name, file, named := strings.Cut(value, "=")
		switch {
		case option == "-fmodule-output":
			e.Modular = true
			if value != "" {
				e.made = e.path(value)
			}
		case option == "-fmodule-file" && named:
			e.Modular = true
			e.files[name] = e.path(file)
		case option == "-fmodule-mapper":
			e.Modular = true
			e.readMapper(value)
		case strings.HasPrefix(a, "@") && strings.HasSuffix(a, ".modmap"): // CMake writes it with the first build
			e.Modular, early = true, len(args)
		default:
			e.Modular = e.Modular || a == "-fmodules-ts" || a == "-fmodules" || a == "c++-module" || option == "-fprebuilt-module-path"
			args = append(args, a)
		}
	}
	if e.Modular = e.Modular || IsInterface(e.Source); !e.Modular {
		return
	}
	e.Args = args
	b, _ := os.ReadFile(e.Source)
	e.lines = lines(b)
	module := ""
	add := func(name string) {
		if name != e.Module && !slices.ContainsFunc(e.Imports, func(m Import) bool { return m.Name == name }) {
			e.Imports = append(e.Imports, Import{Name: name})
		}
	}
	if m := declares.FindSubmatch(b); m != nil {
		e.Part = true
		module = string(m[2])
		name := module + strings.Join(strings.Fields(string(m[3])), "")
		if len(m[1]) > 0 || len(m[3]) > 0 {
			e.Module = name
		} else {
			add(name)
		}
	}
	if e.Module != "" && early >= 0 {
		e.Args = slices.Insert(e.Args, early, "-x", "c++-module")
	}
	if e.made == "" {
		e.made = e.files[e.Module]
	}
	for _, m := range imports.FindAllSubmatch(b, -1) {
		name := strings.Join(strings.Fields(string(m[1])), "")
		if strings.HasPrefix(name, ":") {
			name = module + name
		}
		add(name)
	}
	for _, name := range slices.Sorted(maps.Keys(e.files)) {
		add(name)
	}
}

func lines(source []byte) string {
	all := append(declares.FindAll(source, -1), imports.FindAll(source, -1)...)
	return string(bytes.Join(all, []byte("\n")))
}

func (e *Entry) Rewired() bool {
	b, err := os.ReadFile(e.Source)
	return err == nil && lines(b) != e.lines
}

func (e *Entry) readMapper(file string) {
	b, _ := os.ReadFile(e.path(file))
	root := ""
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) != 2 {
			continue
		}
		if f[0] == "$root" {
			root = f[1]
			continue
		}
		if !filepath.IsAbs(f[1]) {
			f[1] = filepath.Join(root, f[1])
		}
		e.files[f[0]] = e.path(f[1])
	}
}

func IsInterface(path string) bool {
	switch filepath.Ext(path) {
	case ".cppm", ".ccm", ".cxxm", ".c++m", ".ixx", ".mxx", ".mpp":
		return true
	}
	return false
}

func (e *Entry) Interface() string { return e.made }

func (e *Entry) SameModule() string { return e.hash }

func (e *Entry) CompileModule(dir, deps string, clang bool) (args []string, out string) {
	args = append(e.flags(), "-MD", "-MF", deps)
	if clang {
		out = filepath.Join(dir, "module.pcm")
		return append(args, "--precompile", e.source(), "-o", out), out
	}
	return append(args, "-fmodule-only", "-c", e.source(), "-o", filepath.Join(dir, "module.o")), filepath.Join(dir, "module.gcm")
}

// gcc reads from a file where modules are, and writes the entry's own to out.
func (e *Entry) WithModules(args []string, files map[string]string, mapper, out string, clang bool) ([]string, error) {
	files = maps.Clone(files)
	for _, m := range e.Imports {
		if m.From == nil && m.File != "" {
			files[m.Name] = m.File
		}
	}
	var more []string
	if clang {
		for _, name := range slices.Sorted(maps.Keys(files)) {
			more = append(more, "-fmodule-file="+name+"="+files[name])
		}
		return slices.Insert(args, len(e.Compiler()), more...), nil
	}
	if e.Module != "" {
		files[e.Module] = out
	}
	text := ""
	for _, name := range slices.Sorted(maps.Keys(files)) {
		text += name + " " + files[name] + "\n"
	}
	more = []string{"-Mno-modules", "-fmodule-mapper=" + mapper}
	return slices.Insert(args, len(e.Compiler()), more...), os.WriteFile(mapper, []byte(text), 0o600)
}
