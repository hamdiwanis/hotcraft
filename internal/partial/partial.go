// Package partial builds a test from only the files that it needs.
package partial

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/child"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/private"
)

type Options struct {
	DB     string // the folder with compile_commands.json
	Source string
	Target string // the program that it is a part of, if there are several
	All    bool   // name all files that are left out
	Say    func(string)
}

// Dir returns the folder of the program that Build makes, and the program.
func (o *Options) Dir() (dir, exe string, err error) {
	cache, err := private.Cache()
	if err != nil {
		return "", "", err
	}
	db, err := filepath.Abs(o.DB)
	if err != nil {
		return "", "", err
	}
	src, err := filepath.Abs(o.Source)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(db + "\n" + src + "\n" + o.Target))
	name := filepath.Base(src)
	dir = filepath.Join(cache, "tests", hex.EncodeToString(sum[:8]))
	return dir, filepath.Join(dir, strings.TrimSuffix(name, filepath.Ext(name))), nil
}

type test struct {
	Options
	ctx     context.Context
	project project
	made    map[string]*step
	link    *step
	inputs  []input
	object  *object
	all     []*object // in the order in which they are linked
	byPath  map[string]*object
	libs    []string // shared libraries of the project
}

// Build stops when ctx ends, with all that it has started.
func Build(ctx context.Context, o Options) error {
	dir, exe, err := o.Dir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	clean(filepath.Dir(dir))
	t := &test{Options: o, ctx: ctx, byPath: map[string]*object{}}
	entries, err := t.load()
	if err != nil {
		return err
	}
	if err := t.find(entries); err != nil {
		return err
	}
	if err := t.open(entries); err != nil {
		return err
	}
	build := slices.Clone(t.libs)
	for {
		p := makePlan(t.object, t.all, t.roots())
		var todo []*object
		for _, n := range p.need {
			if !n.fresh && (t.object.syms != nil || n == t.object || n.syms == nil) {
				todo = append(todo, n)
			}
		}
		if len(todo) == 0 {
			out, err := t.run(p, dir, exe)
			if err != nil {
				return err
			}
			if out == "" {
				t.report(p)
				return t.save(p, dir)
			}
			if todo = t.guess(p, out); len(todo) == 0 {
				return fmt.Errorf("linking failed\n%s", demangle(out))
			}
		}
		for _, n := range todo {
			build = append(build, n.path)
		}
		if err := t.project.build(build); err != nil {
			return err
		}
		build = nil
		for _, n := range todo {
			if n.syms, err = read(n.path, !n.lazy); err != nil {
				return err
			}
			n.fresh = true
		}
	}
}

func (t *test) load() ([]compdb.Entry, error) {
	entries, err := compdb.Load(t.DB, nil)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("compile_commands.json lists no C or C++ files")
	}
	if t.project, err = open(t.ctx, entries[0].Dir, t.Say); err != nil {
		return nil, err
	}
	if err := t.project.refresh(); err != nil {
		return nil, err
	}
	return compdb.Load(t.DB, nil)
}

func clean(dir string) {
	all, _ := os.ReadDir(dir)
	for _, d := range all {
		if fi, err := d.Info(); err == nil && time.Since(fi.ModTime()) > 30*24*time.Hour {
			os.RemoveAll(filepath.Join(dir, d.Name()))
		}
	}
}

func (t *test) find(entries []compdb.Entry) error {
	src, err := filepath.Abs(t.Source)
	if err != nil {
		return err
	}
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	known := false
	var names []string
	for _, e := range entries {
		if e.Source != src {
			if other, err := os.Stat(e.Source); filepath.Base(e.Source) != filepath.Base(src) || err != nil || !os.SameFile(fi, other) {
				continue
			}
		}
		known = true
		o := e.Object()
		if o == "" {
			continue
		}
		made, err := t.project.steps(o)
		if err != nil {
			return err
		}
		for _, s := range made {
			if s.kind != program || !slices.ContainsFunc(s.inputs(made), func(in input) bool { return in.path == o }) {
				continue
			}
			name := s.out
			if r, err := filepath.Rel(e.Dir, s.out); err == nil && filepath.IsLocal(r) {
				name = r
			}
			if t.Target != "" && t.Target != name && t.Target != filepath.Base(name) && abs(e.Dir, t.Target) != s.out {
				continue
			}
			names = append(names, name)
			t.made, t.link = made, s
			t.object = &object{path: o}
		}
	}
	slices.Sort(names)
	switch {
	case !known:
		return fmt.Errorf("%s isn't in %s", t.Source, filepath.Join(t.DB, "compile_commands.json"))
	case len(names) == 0 && t.Target != "":
		return fmt.Errorf("no program called %s is linked from %s", t.Target, t.Source)
	case len(names) == 0:
		return fmt.Errorf("no program is linked from %s directly", t.Source)
	case len(names) > 1:
		return fmt.Errorf("%s is part of several programs: %s; choose one with -target", t.Source, strings.Join(names, ", "))
	}
	return nil
}

func (t *test) open(entries []compdb.Entry) error {
	sources := map[string]string{}
	for _, e := range entries {
		sources[e.Object()] = e.Source
	}
	t.inputs = t.link.inputs(t.made)
	add := func(path string, lazy bool) {
		o := t.byPath[path]
		if o == nil {
			if o = (&object{path: path}); path == t.object.path {
				o = t.object
			}
			t.byPath[path] = o
			t.all = append(t.all, o)
			o.source, o.lazy = sources[path], lazy
		}
		o.lazy = o.lazy && lazy
	}
	for _, in := range t.inputs {
		s := t.made[in.path]
		switch {
		case in.path == "":
		case strings.HasSuffix(in.path, ".o"):
			add(in.path, false)
		case s != nil && s.kind == archive:
			for _, m := range s.members {
				add(m, !in.whole)
			}
		case s != nil && s.kind == shared:
			t.libs = append(t.libs, in.path)
		}
	}
	each(t.all, (*object).look)
	if t.object.syms == nil {
		t.object.syms, _ = read(t.object.path, true)
	}
	return nil
}

func (t *test) roots() []string {
	out := []string{"main", "_main"}
	for _, in := range t.inputs {
		if library.MatchString(in.path) {
			if s, err := read(in.path, false); err == nil {
				out = append(out, s.needs...)
			}
		}
		for _, o := range strings.Split(in.text, ",") {
			for _, u := range []string{"--undefined=", "-u="} {
				if n, ok := strings.CutPrefix(o, u); ok {
					out = append(out, n)
				}
			}
		}
	}
	return out
}

// run links with the project's own command, and returns what the linker said if that failed.
func (t *test) run(p *plan, dir, exe string) (string, error) {
	args := []string{t.link.args[0]}
	at := filepath.Dir(t.link.out)
	origin := strings.NewReplacer("$ORIGIN", at, "@loader_path", at, "@executable_path", at)
	stamp := &strings.Builder{}
	note := func(path string) {
		if fi, err := os.Stat(path); err == nil {
			fmt.Fprintln(stamp, path, fi.Size(), fi.ModTime().UnixNano())
		}
	}
	type lib struct {
		args []string
		out  string
		dir  string
	}
	var libs []lib
	made := map[string]string{}
	for _, in := range t.inputs {
		s := t.made[in.path]
		switch {
		case in.path == "":
			args = append(args, origin.Replace(in.text))
		case strings.HasSuffix(in.path, ".o"):
			if p.in[t.byPath[in.path]] {
				args = append(args, in.path)
				note(in.path)
			}
		case s != nil && s.kind == archive:
			if made[in.path] == "" {
				var members []string
				for _, m := range s.members {
					if p.in[t.byPath[m]] {
						members = append(members, m)
						note(m)
					}
				}
				if len(members) == 0 {
					continue
				}
				out := filepath.Join(dir, fmt.Sprint(len(libs)), filepath.Base(in.path))
				made[in.path] = out
				ops := s.args[1]
				if !strings.Contains(ops, "s") {
					ops += "s" // with an index
				}
				libs = append(libs, lib{append([]string{s.args[0], ops, out}, members...), out, s.dir})
			}
			args = append(args, made[in.path])
		default:
			args = append(args, in.path)
			note(in.path)
		}
	}
	fmt.Fprintf(stamp, "%q\n", args)
	was, _ := os.ReadFile(filepath.Join(dir, "stamp"))
	if string(was) == stamp.String() && exists(exe) {
		return "", nil
	}
	os.Remove(filepath.Join(dir, "stamp"))
	for _, l := range libs {
		if err := os.MkdirAll(filepath.Dir(l.out), 0o700); err != nil {
			return "", err
		}
		os.Remove(l.out)
		cmd := exec.Command(l.args[0], l.args[1:]...)
		cmd.Dir = l.dir
		if b, err := child.Output(t.ctx, cmd); err != nil {
			return "", fmt.Errorf("%s: %w\n%s", l.args[0], err, b)
		}
	}
	tmp := fmt.Sprintf("%s.%d", exe, os.Getpid())
	cmd := exec.Command(args[0], append(args[1:], "-o", tmp)...)
	cmd.Dir = t.link.dir
	if b, err := child.Output(t.ctx, cmd); err != nil {
		os.Remove(tmp)
		if len(b) == 0 {
			return "", err
		}
		return b, nil
	}
	return "", errors.Join(os.Rename(tmp, exe), os.WriteFile(filepath.Join(dir, "stamp"), []byte(stamp.String()), 0o600))
}

func (t *test) report(p *plan) {
	name := filepath.Base(t.link.out)
	text := fmt.Sprintf("%s needs %d of the %d files of %s", filepath.Base(t.Source), len(p.need), len(t.all), name)
	if n := len(p.tests); n > 0 {
		text += fmt.Sprintf(", without %d other test", n)
		if n > 1 {
			text += "s"
		}
		if t.All {
			text += ":"
			for _, o := range p.tests {
				text += " " + filepath.Base(o.source)
			}
		}
	}
	t.Say(text)
	if n := len(p.unsure); n > 0 {
		t.Say(fmt.Sprintf("never compiled: %d of the others. hcc can't tell whether %s would use one of them instead", n, name))
	}
}

// save leaves out files that could be taken for one of the program. Without -g, all could.
func (t *test) save(p *plan, dir string) error {
	type entry struct {
		Directory string   `json:"directory"`
		File      string   `json:"file"`
		Arguments []string `json:"arguments"`
	}
	needed, debug := map[string]bool{}, false
	for _, o := range p.need {
		needed[o.path], needed[filepath.Base(o.source)] = true, true
	}
	all, err := compdb.All(t.DB, nil)
	if err != nil {
		return err
	}
	for _, e := range all {
		debug = debug || e.Object() == t.object.path && slices.ContainsFunc(e.Args, func(a string) bool { return strings.HasPrefix(a, "-g") && a != "-g0" })
	}
	var out []entry
	for _, e := range all {
		if needed[e.Object()] || e.Precompiles() || debug && !needed[filepath.Base(e.Source)] {
			out = append(out, entry{e.Dir, e.Source, e.Args})
		}
	}
	b, err := json.MarshalIndent(out, "", " ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "compile_commands.json")
	tmp := fmt.Sprintf("%s.%d", path, os.Getpid())
	return errors.Join(os.WriteFile(tmp, b, 0o600), os.Rename(tmp, path))
}

func demangle(text string) string {
	cmd := exec.Command("c++filt")
	cmd.Stdin = strings.NewReader(text)
	b, err := cmd.Output()
	if err != nil {
		return strings.TrimSpace(text)
	}
	return string(bytes.TrimSpace(b))
}
