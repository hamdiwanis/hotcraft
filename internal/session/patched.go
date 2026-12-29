package session

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Function is one that was patched since the program started.
type Function struct {
	Name string // demangled
	obj.Place
	Unrun bool // its new code hasn't been called yet

	symbol string
	of     *part
	run
}

// Patched lists the functions that run patched code. The places are those of
// the last compile, and empty if they aren't known. What is said about calls is
// as old as the last Unrun.
func (s *Session) Patched() []Function { return s.patched }

// OnlyHere reports whether the program has changes that its file lacks: it was
// patched after the last build.
func (s *Session) OnlyHere() bool {
	built := at(s.disk.path)
	return len(s.patched) > 0 && built != (version{}) && built.changed < s.latest
}

// note keeps Patched up to date after a patch. stays is the function that
// stays as it was. saved means that the sources changed.
func (s *Session) note(mods []*module, patches []*link.Patch, stays string, saved bool) {
	var symbols []string
	s.rounds, s.latest = s.rounds+1, time.Now().UnixNano()
	was, forks := len(s.patched), s.forks()
	for i, p := range patches {
		find := func(r link.Redirect) int {
			return slices.IndexFunc(s.patched, func(o Function) bool { return o.symbol == r.Name && o.of == mods[i].parts[r.Source] })
		}
		alone := len(p.Nested) + len(p.Recast)
		for j, r := range slices.Concat(p.Nested, p.Recast, p.Redirects) {
			of, n := mods[i].parts[r.Source], find(r)
			if n < 0 {
				n = len(s.patched)
				s.patched, symbols = append(s.patched, Function{symbol: r.Name, of: of}), append(symbols, r.Name)
			} else if n < was && s.patched[n].Name == stays {
				continue
			}
			f := &s.patched[n]
			hook := strings.HasPrefix(r.Name, symbol(before)) || strings.HasPrefix(r.Name, symbol(after)) // for the next patch
			ran := hook || forks || !saved && !f.Unrun
			f.Unrun, f.run = !ran, run{at: r.At, patch: s.rounds, recast: j < alone, ran: ran}
			if o := of.in.prog.Objects[r.Source]; o != nil {
				f.inlined = o.Inlined[r.Name]
			}
		}
	}
	for i, n := range demangle(symbols) {
		s.patched[was+i].Name = n
	}
	s.patched = slices.DeleteFunc(s.patched, func(f Function) bool {
		back := func(p *link.Patch) bool {
			return slices.ContainsFunc(p.Originals, func(r link.Redirect) bool { return r.At == f.at })
		}
		return f.Name == stays && f.patch == s.rounds || slices.ContainsFunc(patches, back)
	})
	for i := range s.patched {
		f := &s.patched[i]
		has := func(p *part) bool {
			o := p.in.prog.Objects[p.unit.Source]
			return o != nil && o.Defs[f.symbol] != nil && o.Defs[f.symbol].Atom != nil
		}
		for _, p := range f.of.in.parts {
			if !has(f.of) && has(p) && p.in.prog.Objects[p.unit.Source].Defs[f.symbol].Global {
				f.of = p
			}
		}
		if f.Place = (obj.Place{}); has(f.of) {
			f.Place = f.of.in.prog.Objects[f.of.unit.Source].Places[f.symbol]
		}
	}
}

// Mistakes returns the output of the compiler for each file that didn't
// compile the last time.
func (s *Session) Mistakes() []*CompileError {
	if s == nil {
		return nil
	}
	var out []*CompileError
	for _, u := range s.units {
		if u.mistake != nil {
			out = append(out, u.mistake)
		}
	}
	return out
}

func (u *unit) judge(err error) {
	u.mistake = nil
	errors.As(err, &u.mistake)
}

// writers matches variables that have a compiler write another file.
var writers = regexp.MustCompile(`^(DEPENDENCIES_OUTPUT|SUNPRO_DEPENDENCIES|CC_(PRINT|LOG)_\w+)=`)

// plain returns an environment in which compilers only write their output, and
// messages in English, so that editors can read them. Everything else about the
// language stays.
func plain(env []string) []string {
	all := ""
	env = slices.DeleteFunc(slices.Clone(env), func(v string) bool {
		if l, ok := strings.CutPrefix(v, "LC_ALL="); ok {
			all = l
			return true
		}
		return strings.HasPrefix(v, "LANGUAGE=") || writers.MatchString(v)
	})
	if all != "" {
		env = append(env, "LANG="+all, "LC_CTYPE="+all)
	}
	return append(env, "LC_MESSAGES=C")
}
