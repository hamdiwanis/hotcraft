// Package config reads hotcraft.json, the settings of a project.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

const Name = "hotcraft.json"

type Settings struct {
	Path string // of the file; the paths in it start at its folder

	Program         string
	Args            []string
	And             []string
	Exe             string
	Build           string
	CompileCommands string
	Log             string
	Ignore          []string
	AddOptions      []string
	DropOptions     []string
	Generate        string
	GenerateFrom    []string
	Jobs            int
	CompileLimit    *int // in seconds; 0 for none
	OnPatch         string
	Notify          bool
	Manual          bool

	ignored map[string]bool // what was asked before
}

type key struct {
	name  string
	value any
	kind  string
}

func (s *Settings) keys() []key {
	const text, list = "a text", "a list of texts"
	return []key{
		{"program", &s.Program, text},
		{"args", &s.Args, list},
		{"and", &s.And, list},
		{"exe", &s.Exe, text},
		{"build", &s.Build, text},
		{"compile_commands", &s.CompileCommands, text},
		{"log", &s.Log, text},
		{"ignore", &s.Ignore, list},
		{"add_options", &s.AddOptions, list},
		{"drop_options", &s.DropOptions, list},
		{"generate", &s.Generate, text},
		{"generate_from", &s.GenerateFrom, list},
		{"jobs", &s.Jobs, "a whole number"},
		{"compile_limit", &s.CompileLimit, "a whole number of seconds"},
		{"on_patch", &s.OnPatch, text},
		{"notify", &s.Notify, "true or false"},
		{"manual", &s.Manual, "true or false"},
	}
}

// Somebody else could have put the file there, to have their commands run.
var ErrForeign = errors.New("it belongs to another user")

// It returns nil if there is no file in dir or above it.
func Find(dir string) (*Settings, error) {
	for at := dir; ; at = filepath.Dir(at) {
		path := filepath.Join(at, Name)
		if link, err := os.Lstat(path); err == nil {
			b, err := read(path, link, dir)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			return parse(path, b)
		}
		if at == filepath.Dir(at) {
			return nil, nil
		}
	}
}

func read(path string, link os.FileInfo, start string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	file, err := f.Stat()
	if err != nil {
		return nil, err
	}
	folder, err := os.Stat(start)
	if err != nil {
		return nil, err
	}
	for _, fi := range []os.FileInfo{link, file} {
		if !trusted(owner(fi), owner(folder), uint32(os.Getuid())) {
			return nil, ErrForeign
		}
	}
	return io.ReadAll(f)
}

func trusted(file, folder, me uint32) bool {
	return file == me || file == 0 || file == folder
}

func owner(fi os.FileInfo) uint32 { return fi.Sys().(*syscall.Stat_t).Uid }

func parse(path string, b []byte) (*Settings, error) {
	line := func(at int64) int { return 1 + bytes.Count(b[:at], []byte("\n")) }
	var whole map[string]json.RawMessage
	if err := json.Unmarshal(b, &whole); err != nil {
		at := int64(0)
		if e := (*json.SyntaxError)(nil); errors.As(err, &e) {
			at = min(e.Offset, int64(len(b)))
		} else {
			err = errors.New("the settings have to be inside { }")
		}
		return nil, fmt.Errorf("%s:%d: %w", path, line(at), err)
	}

	s := &Settings{Path: path}
	keys := s.keys()
	seen := map[string]bool{}
	d := json.NewDecoder(bytes.NewReader(b))
	d.Token()
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		name, _ := t.(string)
		wrong := func(format string, args ...any) error {
			return fmt.Errorf("%s:%d: %s", path, line(d.InputOffset()), fmt.Sprintf(format, args...))
		}
		i := slices.IndexFunc(keys, func(k key) bool { return k.name == name })
		if i < 0 {
			var names []string
			for _, k := range keys {
				names = append(names, k.name)
			}
			return nil, wrong("there is no setting %q, only %s", name, strings.Join(names, ", "))
		}
		if seen[name] {
			return nil, wrong("%q is there twice", name)
		}
		seen[name] = true
		mistake := wrong("%q has to be %s", name, keys[i].kind)
		if d.Decode(keys[i].value) != nil {
			return nil, mistake
		}
		if name == "jobs" && s.Jobs < 1 {
			return nil, wrong("%q has to be 1 or more", name)
		}
		if name == "compile_limit" && s.CompileLimit != nil && *s.CompileLimit < 0 {
			return nil, wrong("%q has to be 0 or more, and 0 is no limit", name)
		}
		if name == "ignore" || name == "generate_from" {
			for _, p := range *keys[i].value.(*[]string) {
				if _, err := filepath.Match(p, ""); err != nil || p == "" {
					return nil, wrong("%q can't have the pattern %q", name, p)
				}
			}
		}
		if name == "add_options" || name == "drop_options" {
			for _, o := range *keys[i].value.(*[]string) {
				if !harmless.MatchString(o) {
					return nil, wrong("%q can't have %s: it may change the code, and a patch wouldn't fit the program then. Only options about warnings and messages work here; change others in the build", name, o)
				}
			}
		}
	}
	switch {
	case s.Args != nil && s.Program == "":
		return nil, fmt.Errorf(`%s: "args" needs "program" too`, path)
	case s.And != nil && s.Program == "":
		return nil, fmt.Errorf(`%s: "and" needs "program" too`, path)
	case slices.ContainsFunc(s.And, func(p string) bool { return strings.TrimSpace(p) == "" }):
		return nil, fmt.Errorf(`%s: a program of "and" is empty`, path)
	case s.GenerateFrom != nil && s.Generate == "":
		return nil, fmt.Errorf(`%s: "generate_from" needs "generate" too`, path)
	}
	return s, nil
}

// These don't change the code. -Wa, -Wl, and -Wp, pass on options that may.
var harmless = regexp.MustCompile(`^(-w|-W[^,]*(=.*)?|-pedantic(-errors)?|-Qunused-arguments|-f(no-)?(diagnostics-|color-diagnostics|caret-diagnostics|ansi-escape-codes|show-).*|-f(error-limit|max-errors|message-length|template-backtrace-limit|macro-backtrace-limit|constexpr-backtrace-limit)=\d+)$`)

func (s *Settings) folder() string { return filepath.Dir(s.Path) }

func (s *Settings) In(path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(s.folder(), path)
}

func (s *Settings) Ignored(path string) bool {
	is, known := s.ignored[path]
	if !known {
		is = slices.ContainsFunc(s.Ignore, func(p string) bool { return s.matches(p, path) })
		if s.ignored == nil {
			s.ignored = map[string]bool{}
		}
		s.ignored[path] = is
	}
	return is
}

// matches works like .gitignore: a pattern stands for a file, or for all that
// is in a folder. Without a slash, it does so in any folder.
func (s *Settings) matches(pattern, path string) bool {
	folders := []string{s.folder()}
	// Compilers may call it by its real name.
	if real, err := filepath.EvalSymlinks(s.folder()); err == nil && real != s.folder() {
		folders = append(folders, real)
	}
	for _, folder := range folders {
		rel, err := filepath.Rel(folder, path)
		inside := err == nil && filepath.IsLocal(rel)
		for at := path; at != folder && at != filepath.Dir(at); at = filepath.Dir(at) {
			ok, _ := filepath.Match(absolute(folder, pattern), at)
			if !ok && inside && anywhere(pattern) {
				ok, _ = filepath.Match(filepath.Clean(pattern), filepath.Base(at))
			}
			if ok {
				return true
			}
		}
	}
	return false
}

func anywhere(pattern string) bool { return !strings.Contains(strings.TrimSuffix(pattern, "/"), "/") }

var escape = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)

func absolute(folder, pattern string) string {
	if filepath.IsAbs(pattern) {
		return filepath.Clean(pattern)
	}
	return filepath.Join(escape.Replace(folder), pattern)
}

func (s *Settings) Inputs() []string {
	var out []string
	for _, p := range s.GenerateFrom {
		from := []string{s.folder()}
		if !anywhere(p) {
			from, _ = filepath.Glob(absolute(s.folder(), p))
		}
		for _, f := range from {
			filepath.WalkDir(f, func(path string, d os.DirEntry, err error) error {
				if err == nil && d.Type().IsRegular() && s.matches(p, path) {
					out = append(out, path)
				}
				return nil
			})
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
