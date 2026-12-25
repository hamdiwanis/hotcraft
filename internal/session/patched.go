package session

import (
	"errors"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
)

// Function is one that was patched since the program started.
type Function struct {
	Name string // demangled
	layout.Place

	symbol, source string
}

// Patched lists the functions that run patched code. The places are those of
// the last compile, and empty if they aren't known.
func (s *Session) Patched() []Function { return s.patched }

// note keeps Patched up to date after a patch. names has the demangled names,
// also of the function that stays as it was.
func (s *Session) note(p *link.Patch, names []string, stays string, units []*unit, objs []compiled) {
	symbols := p.Names()
	for _, r := range p.Redirects {
		name := names[slices.Index(symbols, r.Name)]
		if name != stays && !slices.ContainsFunc(s.patched, func(f Function) bool { return f.symbol == r.Name && f.source == r.Source }) {
			s.patched = append(s.patched, Function{Name: name, symbol: r.Name, source: r.Source})
		}
	}
	for i := range s.patched {
		f := &s.patched[i]
		if n := slices.IndexFunc(units, func(u *unit) bool { return u.Source == f.source }); n >= 0 {
			f.Place = objs[n].places[f.symbol]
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

// plain returns an environment in which compilers write English, so that
// editors can read their messages. Everything else about the language stays.
func plain(env []string) []string {
	all := ""
	env = slices.DeleteFunc(slices.Clone(env), func(v string) bool {
		if l, ok := strings.CutPrefix(v, "LC_ALL="); ok {
			all = l
			return true
		}
		return strings.HasPrefix(v, "LANGUAGE=")
	})
	if all != "" {
		env = append(env, "LANG="+all, "LC_CTYPE="+all)
	}
	return append(env, "LC_MESSAGES=C")
}
