package compdb

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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

// Respond puts the options of response files, @file, in their place. The
// options that hotcraft changes may be among them.
func (e *Entry) Respond() { e.respond(0) }

func (e *Entry) respond(depth int) {
	var out []string
	for i, a := range e.Args {
		name, ok := strings.CutPrefix(a, "@")
		if !ok || i == 0 || depth > 8 {
			out = append(out, a)
			continue
		}
		b, err := os.ReadFile(e.abs(name))
		args, bad := split(strings.ReplaceAll(string(b), "\r", ""))
		if err != nil || bad != nil {
			out = append(out, a)
			continue
		}
		in := Entry{Dir: e.Dir, Args: append([]string{""}, args...)}
		in.respond(depth + 1)
		out = append(out, in.Args[1:]...)
	}
	e.Args = out
}

func (e *Entry) abs(path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(e.Dir, path)
	}
	return filepath.Clean(path)
}

// Watch returns what of a header list to watch: not the system's headers. A
// project may include its own headers with -isystem too.
func (e *Entry) Watch(deps []string) []string {
	root, system := e.root(), e.system()
	return slices.DeleteFunc(deps, func(f string) bool { return !watched(f, root, system) })
}

func watched(file, root string, system []string) bool {
	return root != "/" && within(file, root) || !slices.ContainsFunc(system, func(d string) bool { return within(file, d) })
}

func (e *Entry) root() string {
	root := filepath.Dir(e.Source)
	for root != "/" && root != "." && !within(e.Dir, root) {
		root = filepath.Dir(root)
	}
	return root
}

func (e *Entry) system() []string {
	system := slices.Clone(systemDirs)
	for _, d := range e.values("-isystem", "-idirafter") {
		system = append(system, e.abs(d))
	}
	return system
}

var systemDirs = []string{"/usr/include", "/usr/lib", "/usr/lib64", "/usr/local/include", "/usr/local/lib", "/opt", "/nix", "/Library/Developer", "/Applications"}

func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

var incbin = regexp.MustCompile(`(?i)incbin[^"\n]*"([^"\\\n]+)`)

// Binaries returns the files that a source has the assembler include. No
// header list has them.
func (e *Entry) Binaries() []string {
	b, _ := os.ReadFile(e.Source)
	dirs := []string{e.Dir, filepath.Dir(e.Source)}
	for i, a := range e.Args {
		if d, ok := strings.CutPrefix(a, "-I"); ok && d != "" {
			dirs = append(dirs, e.abs(d))
		} else if ok && i+1 < len(e.Args) {
			dirs = append(dirs, e.abs(e.Args[i+1]))
		}
	}
	var out []string
	for _, m := range incbin.FindAllStringSubmatch(strings.ReplaceAll(string(b), `\"`, `"`), -1) {
		for _, d := range dirs {
			f := m[1]
			if !filepath.IsAbs(f) {
				f = filepath.Join(d, f)
			}
			if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() && !slices.Contains(out, filepath.Clean(f)) {
				out = append(out, filepath.Clean(f))
				break
			}
		}
	}
	return out
}
