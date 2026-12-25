package compdb

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Scan finds the headers that sources may use, much faster than a compiler. It
// takes every #include for true, so there can be too many. Those that only a
// macro names are missing.
type Scan struct {
	Read func(path string) []byte // called once for each file

	files  map[string][]include
	there  map[string]bool
	groups map[string]*group
}

type include struct {
	path   string
	at     int // where the path is in the text
	quoted bool
	next   bool
}

// group is what sources with the same folders share.
type group struct {
	quote, angle []string
	watched      func(string) bool
	found        map[string][]string // the files that one includes itself
}

// Headers returns the ones to watch for an entry.
func (s *Scan) Headers(e *Entry) []string {
	g := s.group(e)
	seen := map[string]bool{e.Source: true}
	var out []string
	var add func(files []string)
	add = func(files []string) {
		for _, f := range files {
			if !seen[f] {
				seen[f] = true
				out = append(out, f)
				add(s.includes(g, f))
			}
		}
	}
	for _, f := range e.values("-include", "-imacros") {
		add(s.find(g, include{path: f, quoted: true}, e.Dir))
	}
	add(s.includes(g, e.Source))
	return out
}

func (s *Scan) group(e *Entry) *group {
	var folders [2][]string
	for i, options := range [][]string{{"-iquote"}, {"-I", "-isystem", "-idirafter"}} {
		for _, o := range options {
			for _, d := range e.values(o) {
				folders[i] = append(folders[i], e.abs(d))
			}
		}
	}
	root, system := e.root(), e.system()
	key := Quote(slices.Concat([]string{root}, folders[0], []string{""}, folders[1], []string{""}, system)...)
	if s.groups == nil {
		s.files, s.there, s.groups = map[string][]include{}, map[string]bool{}, map[string]*group{}
	}
	if s.groups[key] == nil {
		s.groups[key] = &group{folders[0], folders[1], func(f string) bool { return watched(f, root, system) }, map[string][]string{}}
	}
	return s.groups[key]
}

func (s *Scan) includes(g *group, file string) []string {
	if out, ok := g.found[file]; ok {
		return out
	}
	list, ok := s.files[file]
	if !ok {
		list = includes(s.Read(file))
		s.files[file] = list
	}
	var out []string
	for _, i := range list {
		out = append(out, s.find(g, i, filepath.Dir(file))...)
	}
	g.found[file] = out
	return out
}

func (s *Scan) find(g *group, i include, dir string) []string {
	folders := g.angle
	switch {
	case filepath.IsAbs(i.path):
		folders = []string{""}
	case i.quoted:
		folders = slices.Concat([]string{dir}, g.quote, g.angle)
	}
	var out []string
	for _, d := range folders {
		f := filepath.Join(d, i.path)
		if s.exists(f) {
			if g.watched(f) {
				out = append(out, f)
			}
			if !i.next {
				break
			}
		}
	}
	return out
}

func (s *Scan) exists(path string) bool {
	is, ok := s.there[path]
	if !ok {
		fi, err := os.Stat(path)
		is = err == nil && !fi.IsDir()
		s.there[path] = is
	}
	return is
}

func includes(text []byte) (out []include) {
	for at := 0; ; {
		i := bytes.IndexByte(text[at:], '#')
		if i < 0 {
			return out
		}
		at += i + 1
		before := bytes.TrimRight(text[:at-1], " \t")
		if n := len(before); n > 0 && before[n-1] != '\n' && before[n-1] != '/' { // the end of a comment
			continue
		}
		end := bytes.IndexByte(text[at:], '\n')
		if end < 0 {
			end = len(text) - at
		}
		line := bytes.TrimLeft(text[at:at+end], " \t")
		n := bytes.IndexFunc(line, func(r rune) bool { return (r < 'a' || r > 'z') && r != '_' })
		if n < 0 || !slices.Contains([]string{"include", "include_next", "import", "embed"}, string(line[:n])) {
			continue
		}
		next := string(line[:n]) == "include_next"
		line = bytes.TrimLeft(line[n:], " \t")
		if len(line) == 0 || line[0] != '"' && line[0] != '<' {
			continue
		}
		until := byte('"')
		if line[0] == '<' {
			until = '>'
		}
		if n := bytes.IndexByte(line[1:], until); n > 0 {
			out = append(out, include{string(line[1 : n+1]), at + end - len(line) + 1, until == '"', next})
		}
	}
}

// Redirect changes the absolute paths in a text's includes.
func Redirect(text []byte, to func(path string) string) []byte {
	var out []byte
	at := 0
	for _, i := range includes(text) {
		if filepath.IsAbs(i.path) {
			out = append(append(out, text[at:i.at]...), to(i.path)...)
			at = i.at + len(i.path)
		}
	}
	return append(out, text[at:]...)
}

// values returns the arguments of options, joined to them or not.
func (e *Entry) values(options ...string) (out []string) {
	e.arguments(func(o, v string) string {
		if slices.Contains(options, o) {
			out = append(out, v)
		}
		return v
	})
	return out
}

var paths = []string{"-isystem", "-iquote", "-idirafter", "-include", "-imacros", "-I", "-F"}

// arguments calls f with each option that names a file or a folder to include,
// and returns the arguments with what f makes of it.
func (e *Entry) arguments(f func(option, value string) string) []string {
	args := slices.Clone(e.Args)
	for i := 1; i < len(args); i++ {
		for _, o := range paths {
			v, ok := strings.CutPrefix(args[i], o)
			if !ok || o == "-include" && strings.HasPrefix(v, "-") { // -include-pch
				continue
			}
			if v != "" {
				args[i] = o + f(o, v)
				break
			}
			if i++; i < len(args) && args[i] == "-Xclang" {
				i++
			}
			if i < len(args) {
				args[i] = f(o, args[i])
			}
			break
		}
	}
	return args
}

// Under returns the entry for a copy of its folders under root. copied reports
// whether a folder or a file is in it. The result still has the old names.
func (e *Entry) Under(root string, copied func(path string) bool) Entry {
	to := func(path string) string {
		if p := filepath.Clean(path); filepath.IsAbs(path) && (copied(p) || copied(filepath.Dir(p))) {
			return root + p
		}
		return path
	}
	out := Entry{Dir: root + e.Dir, Source: root + e.Source, last: e.last}
	out.Args = e.arguments(func(_, v string) string { return to(v) })
	names := []string{"-ffile-prefix-map=" + root + "="}
	for i, a := range out.Args {
		if filepath.IsAbs(a) && i > 0 && e.isSource(a) {
			out.Args[i] = to(a)
		}
		for _, o := range []string{"-ffile-prefix-map=", "-fdebug-prefix-map=", "-fmacro-prefix-map="} {
			if v, ok := strings.CutPrefix(a, o); ok && filepath.IsAbs(v) {
				names = append(names, o+root+v)
			}
		}
	}
	out.Args = append(out.Args, names...)
	return out
}
