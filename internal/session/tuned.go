package session

import (
	"bytes"
	"errors"
	"slices"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// tune gives variables that the program only reads their new initial values.
// What has another value than the old one keeps it.
func (s *Session) tune(mods []*module, patches []*link.Patch, res *Result) error {
	var names []string
	for i, p := range patches {
		for _, v := range p.Values {
			if ok, err := s.tunes(mods[i], &v); errors.Is(err, agent.ErrClosed) {
				return nil
			} else if err != nil {
				return err
			} else if !ok {
				continue
			}
			for _, at := range v.At {
				write := s.Conn.WriteIn
				if mods[i] == s.exe {
					write = func(at uint64, b []byte) error { return s.Conn.Write(at, b, false) } // in its forks too
				}
				if err := write(at, v.Is); err != nil && !errors.Is(err, agent.ErrClosed) {
					return err
				}
			}
			names = append(names, v.Name)
		}
	}
	slices.Sort(names)
	res.Set = demangle(slices.Compact(names))
	set := func(n string) bool { return slices.Contains(res.Set, n) }
	res.Kept, res.Old = slices.DeleteFunc(res.Kept, set), slices.DeleteFunc(res.Old, set)
	return nil
}

// rehoused returns the reasons why variables can't have a new place.
func (s *Session) rehoused(mods []*module, patches []*link.Patch) (why []string, err error) {
	for i, p := range patches {
		for _, v := range p.Rehoused {
			if ok, err := s.untouched(mods[i], &v); err != nil {
				return nil, err
			} else if !ok {
				why = append(why, v.Name+" would get new memory, but the program has changed it, or uses it in code that hcc has no source of")
			}
		}
	}
	return why, nil
}

// tunes reports whether a variable can get its new initial value, and puts into that what
// stays of the old one.
func (s *Session) tunes(m *module, v *link.Value) (bool, error) {
	if m != s.exe && !s.Conn.Forks.None() {
		return false, nil
	}
	ok, err := s.untouched(m, v)
	return ok && !s.inOld(v.Name), err
}

// untouched reports whether a variable still has its old initial value, and nothing that
// hcc has no source of can use it.
func (s *Session) untouched(m *module, v *link.Value) (bool, error) {
	for _, at := range v.At {
		now, err := s.Conn.Read(at, uint64(len(v.Was)))
		if errors.Is(err, agent.ErrRefused) {
			return false, nil
		} else if err != nil {
			return false, err
		}
		for _, off := range v.Stay {
			copy(v.Is[off:], now[off:off+8])
		}
		for _, p := range v.Pointers {
			if ok, err := s.leads(le.Uint64(now[p.Off:]), p); err != nil || !ok {
				return false, err
			}
			clear(now[p.Off : p.Off+8])
			clear(v.Was[p.Off : p.Off+8])
		}
		if !bytes.Equal(now, v.Was) {
			return false, nil
		}
		if who, err := s.stranger(m, v.Name, at, uint64(len(v.Was))); err != nil || who != "" {
			return false, err
		}
	}
	return true, nil
}

func (s *Session) leads(to uint64, p link.Pointer) (bool, error) {
	if p.Text == nil {
		return to == p.To, nil
	}
	b, err := s.Conn.Read(to, uint64(len(p.Text)))
	if errors.Is(err, agent.ErrRefused) {
		return false, nil
	}
	return bytes.Equal(b, p.Text), err
}

// inOld reports whether a call may still run old code that uses a variable: the new value may
// be too large for it.
func (s *Session) inOld(variable string) bool {
	if len(s.resumes) > 0 {
		return true
	}
	open := func(f *replaced, c *old) bool { return !c.gone && c.code != f.live.code && c.uses(variable) }
	var funcs []*replaced
	for _, f := range s.replaced {
		if slices.ContainsFunc(f.old, func(c *old) bool { return open(f, c) }) {
			funcs = append(funcs, f)
		}
	}
	for i := 0; len(funcs) > 0; i++ {
		stacks, err := s.stacks()
		if err == nil && !slices.ContainsFunc(funcs, func(f *replaced) bool {
			return f.lost(stacks) || slices.ContainsFunc(f.old, func(c *old) bool {
				return open(f, c) && slices.ContainsFunc(stacks, func(t pause.Stack) bool { return c.in(t.At) || c.in(t.Maybe) })
			})
		}) {
			break
		} else if i == enough {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}
