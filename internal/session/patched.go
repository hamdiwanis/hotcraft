package session

import (
	"errors"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Function is one that was patched since the program started.
type Function struct {
	Name string // demangled
	obj.Place

	symbol string
	of     *part
}

// Patched lists the functions that run patched code. The places are those of
// the last compile, and empty if they aren't known.
func (s *Session) Patched() []Function { return s.patched }

// note keeps Patched up to date after a patch. stays is the function that
// stays as it was.
func (s *Session) note(mods []*module, patches []*link.Patch, stays string) {
	var fresh []Function
	var symbols []string
	for i, p := range patches {
		for _, r := range p.Redirects {
			f := Function{symbol: r.Name, of: mods[i].parts[r.Source]}
			if !slices.ContainsFunc(append(slices.Clip(s.patched), fresh...), func(o Function) bool { return o.symbol == f.symbol && o.of == f.of }) {
				fresh, symbols = append(fresh, f), append(symbols, r.Name)
			}
		}
	}
	for i, n := range demangle(symbols) {
		if fresh[i].Name = n; n != stays {
			s.patched = append(s.patched, fresh[i])
		}
	}
	for i := range s.patched {
		f := &s.patched[i]
		f.Place = f.of.in.prog.Objects[f.of.unit.Source].Places[f.symbol]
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
