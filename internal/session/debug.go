package session

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/debug"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

type object struct {
	id    uint64
	image []byte
	funcs []span
	parts []span // what an optimising compiler moved out of them
}

func (s *Session) object(u *unit) string { return filepath.Join(s.tmp, fmt.Sprintf("debug-%p.o", u)) }

// Describe tells debuggers about the last save, which works without it.
func (s *Session) Describe() {
	defer func() {
		for _, u := range s.units {
			if u.keep != "" && !u.edited && !u.pending { // many files can have a changed header
				os.Remove(u.keep)
				u.keep = ""
			}
		}
	}()
	s.introduce()
}

func (s *Session) introduce() {
	for _, p := range s.news {
		s.describePatch(p)
	}
	s.news = nil
}

func (s *Session) describePatch(p *link.Patch) {
	for _, f := range p.Loaded {
		o := object{}
		var steps []uint64
		for _, a := range f.Pieces {
			if a.Kind == obj.Text && obj.IsPart(a.Name()) {
				o.parts = append(o.parts, span{a.Addr, a.Addr + a.Size})
			} else if a.Kind == obj.Text {
				o.funcs = append(o.funcs, span{a.Addr, a.Addr + a.Size})
				steps = append(steps, s.steps(p, a.Addr)...)
			}
		}
		if len(o.funcs) == 0 {
			continue
		}
		var err error
		if o.image, err = debug.Object(p, f, steps); err == nil {
			o.id, err = s.Conn.Describe(o.image)
		}
		if err != nil {
			if s.Notice != nil {
				s.Notice(fmt.Sprintf("a debugger won't know the new code of %s: %v", f.Source, err))
			}
			continue
		}
		s.objects = append(s.objects, o)
	}
}

// describes reports whether an address is in what the agent keeps for debuggers.
func (s *Session) describes(at uint64) bool {
	const header = 32
	return slices.ContainsFunc(s.objects, func(o object) bool { return at >= o.id && at-o.id < header+uint64(len(o.image)) })
}

func (s *Session) retract(n int) {
	for _, o := range s.objects[n:] {
		s.Conn.Forget(o.id)
	}
	s.objects, s.news = s.objects[:n], nil
}

// undescribe drops the descriptions of code that can't run any more.
func (s *Session) undescribe(stacks []pause.Stack) {
	if slices.ContainsFunc(stacks, func(t pause.Stack) bool { return t.Lost }) {
		return
	}
	dead := map[uint64]bool{}
	for _, f := range s.replaced {
		for _, o := range f.old {
			dead[o.at] = true
		}
	}
	runs := func(f span) bool {
		in := func(pc uint64) bool { return pc >= f.from && pc <= f.to }
		return slices.ContainsFunc(stacks, func(t pause.Stack) bool {
			return slices.ContainsFunc(t.At, in) || slices.ContainsFunc(t.Maybe, in)
		})
	}
	s.objects = slices.DeleteFunc(s.objects, func(o object) bool {
		if slices.ContainsFunc(o.funcs, func(f span) bool { return !dead[f.from] }) {
			return false
		}
		return !slices.ContainsFunc(slices.Concat(o.funcs, o.parts), runs) && s.Conn.Forget(o.id) == nil
	})
}

func (s *Session) Where(pc uint64) (file string, line int) {
	for _, o := range s.objects {
		if slices.ContainsFunc(slices.Concat(o.funcs, o.parts), func(f span) bool { return pc >= f.from && pc < f.to }) {
			return debug.Line(o.image, pc)
		}
	}
	return "", 0
}
