package obj

import (
	"slices"
	"strconv"
	"strings"
)

// Made is a variable or an unexported function whose name a macro makes with
// __LINE__ or __COUNTER__, so that an edit elsewhere can change it.
type Made struct {
	In     string // the symbol of the function that it is in, or ""
	Name   string // as it is in the program, or as the compiler wrote it if that's not known yet
	Base   string // with # instead of the number
	Text   string // its statement, up to a body
	Around string // what leads to that in the function
	Past   string // texts that it had since the program started, one per line
	Func   bool
	Counts bool // the number isn't that of the line
	Gone   bool // the program has it, but the source doesn't anymore
}

// Line is how Past has a text.
func (m Made) Line() string { return m.Around + "\t" + m.Text + "\n" }

// Had reports whether it had the text of another one, and Edited returns it with that.
func (m Made) Had(o Made) bool { return strings.Contains("\n"+m.Past, "\n"+o.Line()) }

func (m Made) Edited(to Made) Made {
	to.Past = m.Past
	if l := m.Line(); l != to.Line() && !m.Had(m) {
		to.Past += l
	}
	return to
}

// Label is what a name made by a macro is known by: others can have it in other functions.
type Label struct{ In, Name string }

// Call returns the file with other names for what its macros made. now lists
// that as it is then.
func (f *File) Call(to map[Label]string, now []Made) *File {
	f = f.Compiled()
	same := true
	for l, n := range to {
		same = same && l.Name == n
	}
	if same {
		to = map[Label]string{}
	}
	if same && !slices.ContainsFunc(now, func(m Made) bool { return m.Gone }) {
		return f
	}
	g := *f
	if !same {
		g = *f.copy(func(name string) string { return f.reword(name, to) })
		g.fps = map[*Atom]string{}
		again := func(s string) string { return f.reword(s, to) }
		g.Vars, g.Const, g.Funcs, g.Void = keys(f.Vars, again), keys(f.Const, again), keys(f.Funcs, again), keys(f.Void, again)
		g.Lambdas, g.Places, g.Inlined = keys(f.Lambdas, again), keys(f.Places, again), keys(f.Inlined, again)
		g.Nested, g.Rows, g.memory = keys(f.Nested, again), keys(f.Rows, again), keys(g.memory, again)
		for n, at := range g.Vars {
			g.Vars[n] = again(at)
		}
		for n, k := range g.Nested {
			k.In = again(k.In)
			g.Nested[n] = k
		}
		g.Equate(f.pairs)
	}
	g.original, g.called, g.Made = f, to, now
	return &g
}

func keys[T any](m map[string]T, to func(string) string) map[string]T {
	if m == nil {
		return nil
	}
	out := make(map[string]T, len(m))
	for n, v := range m {
		out[to(n)] = v
	}
	return out
}

// Reword gives the names in a text of the compiler's that Call gave: a symbol, or
// a name with the functions around it.
func (f *File) Reword(s string) string { return f.reword(s, f.called) }

func (f *File) reword(s string, to map[Label]string) string {
	if len(to) == 0 || !strings.ContainsAny(s, "0123456789") {
		return s
	}
	type change struct {
		from, end int
		text      string
	}
	var changes []change
	seen := map[string]bool{}
	for l := range to {
		if seen[l.Name] {
			continue
		}
		seen[l.Name] = true
		for _, at := range f.mentions(s, l.Name) {
			if now := calledIn(s, l.Name, to); now != "" {
				text := now
				if at.from < at.name {
					text = strconv.Itoa(len(now)) + now
				}
				changes = append(changes, change{at.from, at.end, text})
			}
		}
	}
	slices.SortFunc(changes, func(a, b change) int { return b.from - a.from })
	for _, c := range changes {
		s = s[:c.from] + c.text + s[c.end:]
	}
	return s
}

// calledIn returns the new name of what a text mentions. Only the function tells
// those of one name apart.
func calledIn(s, name string, to map[Label]string) string {
	var all []string
	for l, now := range to {
		if l.Name != name {
			continue
		}
		fn := strings.TrimLeft(l.In, "_") // macOS has one more in some places
		in := fn != "" && strings.Contains(s, fn)
		if strings.HasPrefix(fn, "Z") {
			in = in && (strings.Contains(s, "Z"+fn[1:]+"E") || strings.Contains(s, fn+"::"))
		}
		if in {
			return now
		}
		all = append(all, now)
	}
	if slices.Sort(all); all[0] != all[len(all)-1] {
		return ""
	}
	return all[0]
}

type mention struct{ from, name, end int }

// mentions finds a name in a text: as a word, or behind its length in a C++ symbol.
func (f *File) mentions(s, name string) (out []mention) {
	digit := func(i int) bool { return i >= 0 && s[i] >= '0' && s[i] <= '9' }
	word := func(i int) bool {
		return i >= 0 && i < len(s) && (s[i] == '_' || digit(i) || s[i]|0x20 >= 'a' && s[i]|0x20 <= 'z')
	}
	for at := 0; ; at++ {
		i := strings.Index(s[at:], name)
		if i < 0 {
			return out
		}
		at += i
		size, end := strconv.Itoa(len(name)), at+len(name)
		first := at
		for digit(first - 1) {
			first--
		}
		longer := func() bool { // or else the name before it ends with a digit
			n, err := strconv.Atoi(s[first:at])
			last := at
			for word(last) {
				last++
			}
			return first < at-len(size) && err == nil && n <= last-at
		}
		if from := at - len(size); from > 0 && strings.HasSuffix(s[first:at], size) && word(from-1) && !longer() {
			out = append(out, mention{from, at, end})
		} else if !word(end) && (!word(at-1) || f.MachO && s[at-1] == '_' && !word(at-2)) {
			out = append(out, mention{at, at, end})
		}
	}
}

// Keeps reports whether one of these has memory that can change.
func (f *File) Keeps(m Made) bool {
	if m.Func {
		return false
	}
	for n, s := range f.Defs {
		if a := s.Atom; a != nil && (a.Kind == Data || a.Kind == BSS || a.Kind == TLS) && len(f.mentions(n, m.Name)) > 0 {
			return true
		}
	}
	return false
}

// Reworded is Reword before Call has given the names.
func (f *File) Reworded(s string, to map[Label]string) string { return f.reword(s, to) }

// Called returns the names that Call gave.
func (f *File) Called() map[Label]string { return f.called }
