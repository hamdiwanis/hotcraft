package obj

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mangle"
)

// Lambda is what the debug information says about a lambda.
type Lambda struct {
	Captures     string // their layout
	File         string
	Line, Column int64  // 0 if unknown
	Text         string // its source, or "" if that can't be read
	Before       string // what comes before it in its statement, and the heads of the blocks around that

	Head, Body string // the same without comments, or the macro that it comes from
}

// Place is where a function is in the sources.
type Place struct {
	File   string
	Line   int
	Number bool // the result can't be an address
	Single bool // it fits into one register
}

// symbol is a parsed symbol, with the IDs of its unnamed types.
type symbol struct {
	*mangle.Symbol
	types []*mangle.Unnamed
	ids   []string
	bad   bool // it couldn't be read
}

func own(u *mangle.Unnamed) int { return u.Number }

func (f *File) symbol(name string) *symbol {
	if s := f.symbols[name]; s != nil {
		return s
	}
	p, err := mangle.Parse(name)
	if err != nil {
		p = &mangle.Symbol{Text: name}
	}
	s := &symbol{Symbol: p, types: p.Unnamed(), bad: err != nil}
	for _, u := range s.types {
		s.ids = append(s.ids, u.ID(own))
	}
	if f.symbols == nil {
		f.symbols = map[string]*symbol{}
	}
	f.symbols[name] = s
	return s
}

// rename writes a symbol with the number that to has for each unnamed type.
func (s *symbol) rename(to func(i int) int) string {
	if len(s.types) == 0 {
		return s.Text
	}
	return s.Rename(func(u *mangle.Unnamed) int { return to(slices.Index(s.types, u)) })
}

// anonymous returns a symbol without its numbers.
func (f *File) anonymous(name string) string {
	return f.symbol(name).rename(func(int) int { return 0 })
}

// dropOldNames removes second names that only differ in a lambda's number. gcc
// writes them for older versions of the ABI, and they can belong to another
// lambda in this one.
func (f *File) dropOldNames() {
	for _, a := range f.Atoms {
		name, ok := strings.CutPrefix(a.Section, ".text.")
		if !ok || len(a.Names) < 2 || len(f.symbol(name).types) == 0 {
			continue
		}
		a.Names = slices.DeleteFunc(a.Names, func(s *Sym) bool {
			old := s.Name != name && f.anonymous(s.Name) == f.anonymous(name)
			if old && f.Defs[s.Name] == s {
				delete(f.Defs, s.Name)
			}
			return old
		})
	}
}

// text describes an atom. types are the unnamed types in it, which it refers to
// by their place in the list.
type text struct {
	io.Writer
	types []string
}

// sum returns the hash of the text, and the types after a space each.
func (t *text) sum() string {
	return strings.Join(append([]string{hex.EncodeToString(t.Writer.(hash.Hash).Sum(nil)[:16])}, t.types...), " ")
}

func (t *text) place(id string) int {
	i := slices.Index(t.types, id)
	if i < 0 {
		i = len(t.types)
		t.types = append(t.types, id)
	}
	return i
}

// neutral returns a symbol with places instead of numbers.
func (f *File) neutral(t *text, name string) string {
	s := f.symbol(name)
	return s.rename(func(i int) int { return t.place(s.ids[i]) })
}

// part returns the fingerprint of a part of the atom, likewise.
func (t *text) part(fp string) string {
	p := strings.Split(fp, " ")
	for i, id := range p[1:] {
		p[i+1] = fmt.Sprint(t.place(id))
	}
	return strings.Join(p, " ")
}

// Compiled returns the file as the compiler wrote it.
func (f *File) Compiled() *File {
	if f != nil && f.original != nil {
		return f.original
	}
	return f
}

// Unnumbered returns the file as it was before Renumber.
func (f *File) Unnumbered() *File {
	if f != nil && f.unnumbered != nil {
		return f.unnumbered
	}
	return f
}

// Renumber returns the file with other numbers for its unnamed types than the
// compiler gave them. to has those by ID. The file itself stays as it is: a
// program and its libraries can have different numbers for the same one.
func (f *File) Renumber(to map[string]int) *File {
	f = f.Unnumbered()
	number := func(u *mangle.Unnamed) int {
		if n, ok := to[u.ID(own)]; ok {
			return n
		}
		return u.Number
	}
	ids, compiled := map[string]string{}, map[string]int{}
	same := true
	f.syms(func(s *Sym) {
		p := f.symbol(s.Name)
		same = same && p.Rename(number) == s.Name
		for i, u := range p.types {
			ids[p.ids[i]] = u.ID(number)
			compiled[ids[p.ids[i]]] = u.Number
		}
	})
	if same {
		return f
	}
	g := f.copy(func(name string) string { return f.symbol(name).Rename(number) })
	g.original, g.unnumbered, g.numbers, g.compiled = f.Compiled(), f, to, compiled
	for a, fp := range g.fps {
		p := strings.Split(fp, " ")
		for i, id := range p[1:] {
			if n, ok := ids[id]; ok {
				p[i+1] = n
			}
		}
		g.fps[a] = strings.Join(p, " ")
	}
	for name, s := range f.Defs {
		// The name of a type as the program can see it. Some standard libraries
		// compare types by it.
		now := g.Renumbered(name)
		if s.Atom == nil || s.Off != 0 || !isTypeName(name) || now == name {
			continue
		}
		a := g.Defs[now].Atom
		if strings.HasPrefix(name, typeOnWindows) {
			list := lambdaNames.FindAllString(now, -1)
			a.Data = lambdaNames.ReplaceAllFunc(a.Data, func(b []byte) []byte {
				if len(list) > 0 {
					b, list = []byte(list[0]), list[1:]
				}
				return b
			})
		} else {
			_, was, _ := strings.Cut(name, "_ZTS")
			_, now, _ = strings.Cut(now, "_ZTS")
			a.Data = bytes.Replace(a.Data, []byte(was+"\x00"), []byte(now+"\x00"), 1)
		}
		a.Size = uint64(len(a.Data))
		delete(g.fps, a)
	}
	g.Lambdas, g.Places, g.Inlined = current(g, f.Lambdas), current(g, f.Places), current(g, f.Inlined)
	inside := func(path string) string { return inPath.ReplaceAllStringFunc(path, g.Current) }
	g.Rows, g.Temps = make(map[string]*Rows, len(f.Rows)), make(map[string]string, len(f.Temps))
	for path, r := range f.Rows {
		g.Rows[inside(path)] = r
	}
	for n, path := range f.Temps {
		g.Temps[g.Current(n)] = inside(path)
	}
	return g
}

var inPath = regexp.MustCompile(`_+Z[\w$]+|\?[\w$.?@<>*]+`)

// typeOnWindows is what the name of a type's description begins with. That has the type's name too.
const typeOnWindows = "??_R0"

var lambdaNames = regexp.MustCompile(`<lambda_[0-9a-f]+>`)

func isTypeName(name string) bool {
	return strings.HasPrefix(name, typeOnWindows) || strings.HasPrefix(strings.TrimLeft(name, "_"), "ZTS")
}

// Follow gives them the numbers that they have in another object of the same
// source, and what macros made its names.
func (f *File) Follow(o *File) *File {
	if o.called != nil {
		f = f.Call(maps.Clone(o.called), o.Made)
	}
	return f.Renumber(o.numbers)
}

func (f *File) number(u *mangle.Unnamed) int {
	if n, ok := f.numbers[u.ID(own)]; ok {
		return n
	}
	return u.Number
}

// Current returns a symbol that the compiler wrote, with the names and numbers
// that Call and Renumber gave.
func (f *File) Current(name string) string { return f.Renumbered(f.Reword(name)) }

// Renumbered returns a symbol with the numbers that Renumber gave.
func (f *File) Renumbered(name string) string { return f.Numbered(name, f.number) }

// Mentions returns the IDs of the unnamed types in a symbol.
func (f *File) Mentions(name string) []string { return f.symbol(name).ids }

// Numbered returns a symbol with other numbers.
func (f *File) Numbered(name string, to mangle.Numbers) string { return f.symbol(name).Rename(to) }

func current[T any](f *File, by map[string]T) map[string]T {
	out := make(map[string]T, len(by))
	for n, v := range by {
		out[f.Renumbered(n)] = v
	}
	return out
}

// syms calls do with each symbol of the file once.
func (f *File) syms(do func(*Sym)) {
	seen := map[*Sym]bool{}
	visit := func(s *Sym) {
		if s != nil && !seen[s] {
			seen[s] = true
			do(s)
		}
	}
	relocs := func(rs []Reloc) {
		for _, r := range rs {
			visit(r.Sym)
			visit(r.Sub)
		}
	}
	for _, s := range f.Defs {
		visit(s)
	}
	for _, a := range f.Atoms {
		for _, s := range a.Names {
			visit(s)
		}
		relocs(a.Relocs)
		for _, r := range f.Frames[a] {
			if r.CIE != nil {
				relocs(r.CIE.Relocs)
			}
			relocs(r.FDE.Relocs)
		}
	}
}

// Unnamed is a type without a name: a lambda, or a struct or an enum.
type Unnamed struct {
	*mangle.Unnamed
	ID       string
	Class    string // what doesn't change with an edit: what it is, and its parameters
	Compiled int    // the compiler's number, which Renumber may have replaced
	Lambda
	In       string // the symbol of the function that a lambda is in, or ""
	Shared   bool   // other files can have it too
	HasState bool   // it has static variables
	Bodies   []*Sym // of a lambda
	Symbols  []*Sym // definitions that mention it
}

func zero(*mangle.Unnamed) int { return 0 }

// Unnamed lists the unnamed types by ID, and the symbols it couldn't read.
func (f *File) Unnamed() (types map[string]*Unnamed, unread []string) {
	out := map[string]*Unnamed{}
	f.syms(func(s *Sym) {
		p := f.symbol(s.Name)
		if p.bad {
			unread = append(unread, s.Name)
		}
		for i, t := range p.types {
			u := out[p.ids[i]]
			if u == nil {
				u = &Unnamed{Unnamed: t, ID: p.ids[i], Class: t.Class(zero), Compiled: t.Number}
				if n, ok := f.compiled[u.ID]; ok {
					u.Compiled = n
				}
				out[u.ID] = u
			}
			if s.Atom == nil || f.Defs[s.Name] != s || slices.Contains(u.Symbols, s) {
				continue
			}
			u.Symbols = append(u.Symbols, s)
			u.Shared = u.Shared || s.Global
			k := s.Atom.Kind
			u.HasState = u.HasState || k == Data || k == BSS || k == TLS
			if t == p.Body {
				u.Bodies = append(u.Bodies, s)
				u.In = p.In
				if l, ok := f.Lambdas[s.Name]; ok {
					u.Lambda = l
				} else if l, ok := f.Lambdas[strings.TrimPrefix(s.Name, "_")]; ok { // macOS
					u.Lambda = l
				}
			}
		}
	})
	for _, u := range out {
		for _, l := range [][]*Sym{u.Bodies, u.Symbols} {
			slices.SortFunc(l, func(a, b *Sym) int { return strings.Compare(f.anonymous(a.Name)+a.Name, f.anonymous(b.Name)+b.Name) })
		}
		if len(u.Bodies) == 0 {
			continue
		}
		u.Class += " lambda"
		if b := u.Bodies[0]; u.Kind[0] == 'U' {
			// its parameters are in the name
		} else if f.symbol(b.Name).Generic {
			u.Class += " with templates"
		} else {
			u.Class += " " + f.anonymous(b.Name)
		}
	}
	slices.Sort(unread)
	return out, unread
}

// parts returns what tells an unnamed type apart from others.
func (u *Unnamed) parts() []*Sym {
	if len(u.Bodies) > 0 {
		return u.Bodies
	}
	return u.Symbols
}

// Content describes an unnamed type whatever its number: a lambda by its code,
// another type by the functions made for it. The types that those use count
// too, as far as all has them. It's what Unnamed returned.
func (f *File) Content(u *Unnamed, all map[string]*Unnamed) string {
	h := sha256.New()
	seen := map[string]int{}
	var visit func(id string, u *Unnamed)
	visit = func(id string, u *Unnamed) {
		if n, ok := seen[id]; ok {
			fmt.Fprintf(h, "again %d\n", n)
			return
		}
		seen[id] = len(seen)
		if u == nil {
			return
		}
		fmt.Fprintf(h, "%s %d\n", u.Class, len(u.parts()))
		for _, s := range u.parts() {
			fp := strings.Split(f.Fingerprint(s.Atom), " ")
			fmt.Fprintf(h, "%s %d %s\n", f.anonymous(s.Name), s.Off, fp[0])
			for _, id := range fp[1:] {
				visit(id, all[id])
			}
		}
	}
	visit(u.ID, u)
	return hex.EncodeToString(h.Sum(nil))
}

// State describes the initial values of an unnamed type's static variables.
func (f *File) State(u *Unnamed) string {
	h := sha256.New()
	for _, s := range u.Symbols {
		if k := s.Atom.Kind; k == Data || k == BSS || k == TLS {
			fmt.Fprintf(h, "%s %s\n", f.anonymous(s.Name), strings.Split(f.Fingerprint(s.Atom), " ")[0])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Features lists what an unnamed type's code is made of, to see how much two of
// them have in common.
func (f *File) Features(u *Unnamed) map[string]bool {
	out := map[string]bool{}
	for _, s := range u.parts() {
		a := s.Atom
		for _, use := range f.uses(a) {
			out[use] = true
		}
		for i := 0; i+4 <= len(a.Data); i++ {
			out[string(a.Data[i:i+4])] = true
		}
	}
	return out
}
