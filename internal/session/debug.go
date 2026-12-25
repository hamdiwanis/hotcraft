package session

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/debug"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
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
	news := s.news
	s.news = nil
	for _, p := range news {
		s.describe(p)
	}
}

func (s *Session) describe(p *link.Patch) {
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
		dead[at] = f.live.from != at+s.exe.prog.JumpSize // or it's in use again
		for _, o := range f.old {
			dead[o.from] = true
		}
	}
	s.objects = slices.DeleteFunc(s.objects, func(o object) bool {
		if slices.ContainsFunc(o.funcs, func(f span) bool { return !dead[f.from] }) {
			return false
		}
		for _, f := range slices.Concat(o.funcs, o.parts) {
			if slices.ContainsFunc(at, func(pc uint64) bool { return pc >= f.from && pc <= f.to }) {
				return false
			}
		}
		return s.Conn.Forget(o.id) == nil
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
