package compdb

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Scan finds the headers that sources may use, much faster than a compiler. It
// takes every #include and __has_include for true, so there can be too many.
// Those that only a macro names are missing.
type Scan struct {
	Read func(path string) []byte // called once for each file

	files  map[string][]include
	there  map[string]bool
	links  links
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
	found        map[string]headers // the files that one includes itself
}

type headers struct {
	files  []string
	absent []string // where a file would be taken instead, if there was one
}

// Headers returns the ones to watch for an entry and the sources of modules, and
// where a new file would make a difference.
func (s *Scan) Headers(e *Entry) (files, absent []string) {
	files, absent = s.headers(e)
	for _, m := range e.needs() {
		more, gone := s.headers(m)
		for _, f := range append(more, m.Source) {
			if f != e.Source && !slices.Contains(files, f) {
				files = append(files, f)
			}
		}
		absent = append(absent, gone...)
	}
	return files, absent
}

func (s *Scan) headers(e *Entry) (files, absent []string) {
	g := s.group(e)
	seen, gone := map[string]bool{e.Source: true}, map[string]bool{}
	var add func(h headers)
	add = func(h headers) {
		for _, f := range h.absent {
			if !gone[f] {
				gone[f], absent = true, append(absent, f)
			}
		}
		for _, f := range h.files {
			if !seen[f] {
				seen[f], files = true, append(files, f)
				add(s.includes(g, f))
			}
		}
	}
	if e.PCH != "" {
		add(headers{files: []string{e.PCH}})
	}
	for _, f := range e.values("-include", "-imacros") {
		add(s.find(g, include{path: f, quoted: true}, e.Dir))
	}
	add(s.includes(g, e.Source))
	return files, absent
}

func (s *Scan) group(e *Entry) *group {
	quote, angle := e.folders("-iquote"), e.folders("-I", "-isystem", "-idirafter")
	root, system := e.root(), e.system()
	key := Quote(slices.Concat([]string{root}, quote, []string{""}, angle, []string{""}, system)...)
	if s.groups == nil {
		s.files, s.there, s.links, s.groups = map[string][]include{}, map[string]bool{}, links{}, map[string]*group{}
	}
	if s.groups[key] == nil {
		s.groups[key] = &group{quote, angle, func(f string) bool { return watched(f, root, system) }, map[string]headers{}}
	}
	return s.groups[key]
}

func (s *Scan) includes(g *group, file string) headers {
	if out, ok := g.found[file]; ok {
		return out
	}
	list, ok := s.files[file]
	if !ok {
		list, _, _ = includes(s.Read(file))
		s.files[file] = list
	}
	var out headers
	for _, i := range list {
		h := s.find(g, i, filepath.Dir(file))
		out.files, out.absent = append(out.files, h.files...), append(out.absent, h.absent...)
	}
	g.found[file] = out
	return out
}

func (s *Scan) find(g *group, i include, dir string) (out headers) {
	folders := g.angle
	switch {
	case filepath.IsAbs(i.path):
		folders = []string{""}
	case i.quoted:
		folders = slices.Concat([]string{dir}, g.quote, g.angle)
	}
	for _, d := range folders {
		f := s.links.path(d, i.path)
		is, watched := s.exists(f), g.watched(f)
		if is && watched {
			out.files = append(out.files, f)
		} else if watched {
			out.absent = append(out.absent, f)
		}
		if is && !i.next {
			break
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

// includes returns the files that a text includes or looks for. whole is false
// if one has no plain name, and macros is true if each of those is a macro after #include.
func includes(text []byte) (out []include, whole, macros bool) {
	whole, macros = true, true
	add := func(at int, next, macro bool) {
		line := text[:at+lineEnd(text[at:])]
		i, ok := named(line, at)
		if i.next = next; ok {
			out = append(out, i)
			return
		}
		whole = false
		rest := line[at+blank(line[at:]):]
		macros = macros && macro && len(rest) > 0 && (rest[0] == '_' || rest[0]|0x20 >= 'a' && rest[0]|0x20 <= 'z')
	}
	for _, mark := range []string{"#", "%:", "??="} {
		for at := 0; ; {
			i := bytes.Index(text[at:], []byte(mark))
			if i < 0 {
				break
			}
			at += i + len(mark)
			before := bytes.TrimRight(text[:at-len(mark)], " \t\v\f")
			if len(before) > 0 && !bytes.HasSuffix(before, []byte("\n")) && !bytes.HasSuffix(before, []byte("*/")) {
				continue
			}
			start := at + blank(text[at:])
			n := bytes.IndexFunc(text[start:], func(r rune) bool { return (r < 'a' || r > 'z') && r != '_' })
			if n < 0 {
				break
			}
			switch word := string(text[start : start+n]); word {
			case "include", "include_next", "import", "embed":
				add(start+n, word == "include_next", word != "embed")
			default:
				half := strings.HasPrefix("include_next", word) || strings.HasPrefix("import", word) || strings.HasPrefix("embed", word)
				if half && text[start+n] == '\\' {
					whole, macros = false, false
				}
			}
		}
	}
	for at := 0; ; {
		i := bytes.Index(text[at:], []byte("__has_"))
		if i < 0 {
			break
		}
		at += i + len("__has_")
		for _, w := range []string{"include_next", "include", "embed"} {
			if rest, ok := bytes.CutPrefix(text[at:], []byte(w)); ok {
				before := bytes.TrimRight(text[:at-len("__has_")], " \t")
				if rest = rest[blank(rest):]; len(rest) > 0 && rest[0] == '(' && !bytes.HasSuffix(before, []byte("define")) {
					add(len(text)-len(rest)+1, w == "include_next", false)
				}
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b include) int { return a.at - b.at })
	return out, whole, macros
}

// blank returns how long the white space and the comments are at the start of a text.
func blank(text []byte) int {
	for at := 0; ; {
		rest := text[at:]
		i := 0
		switch {
		case len(rest) > 0 && bytes.IndexByte([]byte(" \t\v\f"), rest[0]) >= 0:
			i = 1
		case bytes.HasPrefix(rest, []byte("\\\n")):
			i = 2
		case bytes.HasPrefix(rest, []byte("\\\r\n")):
			i = 3
		case bytes.HasPrefix(rest, []byte("/*")):
			if i = bytes.Index(rest[2:], []byte("*/")); i >= 0 {
				i += 4
			}
		}
		if i <= 0 {
			return at
		}
		at += i
	}
}

// lineEnd returns where a line ends that may go on after a backslash.
func lineEnd(text []byte) int {
	for at := 0; ; {
		n := bytes.IndexByte(text[at:], '\n')
		if n < 0 {
			return len(text)
		}
		if at += n; !bytes.HasSuffix(bytes.TrimSuffix(text[:at], []byte("\r")), []byte("\\")) {
			return at
		}
		at++
	}
}

// named returns the path in quotes or angle brackets that is next in a text.
func named(text []byte, at int) (i include, ok bool) {
	rest := text[at+blank(text[at:]):]
	if len(rest) == 0 || rest[0] != '"' && rest[0] != '<' {
		return i, false
	}
	until := byte('"')
	if rest[0] == '<' {
		until = '>'
	}
	n := bytes.IndexByte(rest[1:], until)
	if n <= 0 {
		return i, false
	}
	return include{path: string(rest[1 : n+1]), at: len(text) - len(rest) + 1, quoted: until == '"'}, true
}

// Redirect changes the absolute paths in a text's includes.
func Redirect(text []byte, to func(path string) string) []byte {
	var out []byte
	at := 0
	list, _, _ := includes(text)
	for _, i := range list {
		if filepath.IsAbs(i.path) {
			out = append(append(out, text[at:i.at]...), to(i.path)...)
			at = i.at + len(i.path)
		}
	}
	return append(out, text[at:]...)
}

// given is an option that names a file or a folder to include, at args[from:to].
type given struct {
	option, value string
	from, to      int
}

var paths = []string{"-isystem", "-iquote", "-idirafter", "-include-pch", "-include", "-imacros", "-I", "-F"}

// including finds these options, or all that name a file or a folder to include. The
// value may be joined to one, and all of it passed on by -Xclang or -Xpreprocessor.
func including(args []string, options ...string) (out []given) {
	for i := 1; i < len(args); i++ {
		from, next := i, 1
		if args[i] == "-Xclang" || args[i] == "-Xpreprocessor" {
			if i, next = i+1, 2; i == len(args) {
				break
			}
		}
		n := slices.IndexFunc(paths, func(o string) bool { return strings.HasPrefix(args[i], o) })
		if n < 0 {
			continue
		}
		o, value := paths[n], args[i][len(paths[n]):]
		if value == "" {
			if i += next; i >= len(args) {
				break
			}
			value = args[i]
		}
		if len(options) == 0 || slices.Contains(options, o) {
			out = append(out, given{o, value, from, i + 1})
		}
	}
	return out
}

func without(args []string, list []given) (out []string) {
	at := 0
	for _, g := range list {
		out = append(out, args[at:g.from]...)
		at = g.to
	}
	return append(out, args[at:]...)
}

func (e *Entry) values(options ...string) (out []string) {
	for _, g := range including(e.Args, options...) {
		out = append(out, g.value)
	}
	return out
}

// Under returns the entry for a copy of its folders under root. copied reports
// whether a folder or a file is in it. The result still has the old names.
func (e *Entry) Under(root string, copied func(path string) bool) Entry {
	return *e.under(root, copied, map[*Entry]*Entry{})
}

func (e *Entry) under(root string, copied func(path string) bool, done map[*Entry]*Entry) *Entry {
	if done[e] != nil {
		return done[e]
	}
	to := func(path string) string {
		if p := filepath.Clean(path); filepath.IsAbs(path) && (copied(p) || copied(filepath.Dir(p))) {
			return root + p
		}
		return path
	}
	out := &Entry{Dir: root + e.Dir, Source: root + e.Source, Root: root, modules: e.modules, Exact: e.Exact}
	done[e] = out
	out.hash += root
	out.Imports = slices.Clone(e.Imports)
	for i, m := range out.Imports {
		if m.From != nil {
			out.Imports[i].From = m.From.under(root, copied, done)
		}
	}
	if e.PCH != "" {
		out.PCH = to(e.PCH)
	}
	out.Args = slices.Clone(e.Args)
	for _, g := range including(e.Args) {
		out.Args[g.to-1] = strings.TrimSuffix(out.Args[g.to-1], g.value) + to(g.value)
	}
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
