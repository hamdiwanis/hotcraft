package session

import (
	"fmt"
	"os"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/debug"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

type object struct {
	id    uint64
	image []byte
	funcs []span
}

// Describe tells debuggers about the last patch, which works without it.
func (s *Session) Describe() {
	defer func() {
		for _, u := range s.units {
			if u.keep != "" && !u.edited && !u.pending { // many files can have a changed header
				os.Remove(u.keep)
				u.keep = ""
			}
		}
	}()
	p := s.news
	if s.news = nil; p == nil {
		return
	}
	for _, f := range p.Loaded {
		o := object{}
		var steps []uint64
		for _, a := range f.Pieces {
			if a.Kind == obj.Text {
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

func (s *Session) retract(n int) {
	for _, o := range s.objects[n:] {
		s.Conn.Forget(o.id)
	}
	s.objects, s.news = s.objects[:n], nil
}

// undescribe drops the descriptions of code that can't run any more. at is where threads are.
func (s *Session) undescribe(at []uint64) {
	dead := map[uint64]bool{}
	for at, f := range s.replaced {
		dead[at] = true
		for _, o := range f.old {
			dead[o.from] = true
		}
	}
	s.objects = slices.DeleteFunc(s.objects, func(o object) bool {
		for _, f := range o.funcs {
			if !dead[f.from] || slices.ContainsFunc(at, func(pc uint64) bool { return pc >= f.from && pc <= f.to }) {
				return false
			}
		}
		return s.Conn.Forget(o.id) == nil
	})
}

func (s *Session) Where(pc uint64) (file string, line int) {
	for _, o := range s.objects {
		if slices.ContainsFunc(o.funcs, func(f span) bool { return pc >= f.from && pc < f.to }) {
			return debug.Line(o.image, pc)
		}
	}
	return "", 0
}
