package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// A save goes into the program before hotcraft knows all its files if nothing in
// the others can matter: the save only changes the code of functions that the
// program has once. Learn then links it again, with all that it knows, and
// compares.

// quick is such a patch.
type quick struct {
	u     *unit
	is    compiled
	patch *link.Patch
	left  room // where it begins
}

// alone patches a save without the other files. done is false if it needs them,
// and then nothing happened.
func (s *Session) alone(files map[string]bool, units, ahead []*unit, current func() bool) (res *Result, done bool, err error) {
	t := s.basis
	if len(files) != 1 || len(units) != 1 || !files[units[0].Source] || !s.simple(units[0]) || !s.admit(units[0]) {
		return nil, false, nil
	}
	u, p, was, ctx := units[0], s.exe.parts[units[0].Source], *units[0], s.ctx
	defer func() {
		if !done || s.cut(err) {
			*u, s.ctx = was, ctx
		} else if err != nil {
			u.pending = true
		}
	}()
	began := time.Now()
	u.take(ahead)
	u.keep = s.object(u)
	made, errs := s.compileWhile([]*unit{u}, s.meanwhile)
	if err := context.Cause(s.ctx); err != nil {
		return nil, true, err
	} else if current != nil && !current() {
		return nil, true, ErrStale
	}
	c := made[0]
	used := slices.DeleteFunc(slices.Collect(maps.Keys(c.made)), func(f string) bool { return f == u.Source })
	unfit := func(f string) bool {
		_, ok := t.base[u].made[f]
		return !ok || compdb.Dialect(f) != "" // others may get a header that is new here
	}
	if errs[0] != nil || !u.current() || len(t.changed(used)) > 0 || slices.ContainsFunc(used, unfit) || !maps.Equal(p.types, c.types) {
		return nil, false, nil
	}
	names, ok := obj.Edited(s.exe.prog.Objects[u.Source].Compiled(), c.file, s.exe.offers)
	if !ok || len(names) == 0 || len(s.lacking()) > 0 || s.occupied(u, names) {
		return nil, false, nil
	}
	res = &Result{Compile: time.Since(began), Sources: 1}
	if c.fast {
		res.Fast = 1
	}
	if c.again {
		res.Again = 1
	}
	began = time.Now()
	q, patches, err := s.linkAlone(u)
	if err != nil || !s.nothingElse(patches[0], names) {
		return nil, false, nil
	}
	left := s.exe.left()
	res.Link = time.Since(began)
	by := q.by(patches)
	fits, old := s.comparing(s.origins([]*unit{u}))
	s.fits = fits
	err = s.change(q.mods, patches, by, res, carry{}, true, func() {
		q.live(patches, by, res)
		t.early = append(t.early, &quick{u, c, patches[0], left})
		s.unmoved = append(append(s.unmoved, patches[0].Redirects...), patches[0].Originals...)
	})
	if errors.As(err, new(*link.Restart)) {
		return nil, false, nil
	} else if err != nil {
		return nil, true, err
	}
	s.Conn.Forks.Check(old)
	u.edited, u.pending, u.waiting, u.was = true, false, false, compiled{}
	s.Retry()
	s.release()
	res.Notes = append(res.Notes, s.gates.exposed()...)
	s.note(q.mods, patches, "", true)
	res.Forks, res.Behind = s.forked()
	s.nameForks()
	for _, c := range t.crashed {
		s.early = append(s.early, s.describe(c))
	}
	return res, true, nil
}

// simple reports whether the program and the session have nothing that could
// make files other than the unit's matter.
func (s *Session) simple(u *unit) bool {
	t, n := s.basis, &s.around
	if len(s.libs)+len(s.comers)+len(t.libs)+len(s.stopped)+len(s.early)+len(s.unread.changes)+len(s.untold)+len(n.arrived)+len(n.gone)+len(n.options)+len(s.Conn.Forks.PIDs()) > 0 ||
		n.fresh != nil || s.Debugged() || s.Agree != nil {
		return false
	}
	for name := range s.exe.im.Globals {
		if strings.Contains(name, "hotcraft_") {
			return false
		}
	}
	return !u.lib && !s.exe.im.Shared(u.Source) && !slices.ContainsFunc(s.units, func(v *unit) bool {
		return v.Optimised() != "" || v.optimised != nil || !v.Plain() || v.news || v.waiting || v.pending && v != u ||
			!t.told(v) && !s.exe.im.Describes(v.Source) // it may include u
	})
}

// admit tells the linker what the program has of one file. A second
// description of the program is for this: Learn begins with the first one.
func (s *Session) admit(u *unit) bool {
	t, m := s.basis, s.exe
	whole := func() bool {
		p := m.parts[u.Source]
		return p != nil && p.used && !p.lost && !m.prog.Partial[u.Source]
	}
	if m.parts[u.Source] != nil {
		return whole()
	}
	in := slices.DeleteFunc(slices.Clone(t.in), func(e *member) bool { return e.Source != u.Source })
	if len(in) != 1 || in[0].of != u || in[0].locals == nil || in[0].unsure != "" {
		return false
	}
	t.mu.Lock()
	c, ok := t.found[u]
	failed := t.errs[u] != nil
	t.mu.Unlock()
	if mine := slices.Contains(t.units, u); !mine {
		c = u.last
	} else if !ok || failed {
		return false
	}
	if c.file == nil || t.outdated(m, in[0], c.made) != "" {
		return false
	}
	if _, again := t.base[u]; !again && ok {
		u.deps, u.last, u.made = c.deps, c, c.made
		u.remember(c)
	}
	t.base[u] = c
	m.linked(func() {
		if t.real == nil {
			t.real = m.prog
			p := newModule(m.path, m.im).prog
			is := *m.prog
			is.Globals, is.Locals, is.Objects, is.Partial = m.known(m.im.Globals), p.Locals, p.Objects, p.Partial
			is.Unsure, is.Optimised, is.Fresh, is.Foreign = p.Unsure, p.Optimised, p.Fresh, p.Foreign
			m.prog = &is
		}
		s.fill(m, in, func(*unit) (compiled, string) { return c, "" })
	})
	return whole()
}

// linked does something with addresses as they are in the program's file.
func (m *module) linked(do func()) {
	at, by := m.at, m.slid
	m.at = agent.Image{}
	m.slide(-by)
	do()
	m.at = at
	m.slide(by)
}

// offers reports whether the program has a symbol that no other file can have,
// or finds it in a library already.
func (m *module) offers(name string) bool {
	y, ok := m.im.Globals[name]
	_, slot := m.im.Library.Slots[name]
	return ok && !y.Weak || slot
}

// occupied reports whether a thread stays in one of these functions, or may do so.
func (s *Session) occupied(u *unit, names []string) bool {
	for range 5 {
		if !s.inside(u, names) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
	return true
}

func (s *Session) inside(u *unit, names []string) bool {
	stacks, err := s.stacks()
	return err != nil || slices.ContainsFunc(names, func(n string) bool {
		k := s.exe.prog.Globals[n]
		if k == nil {
			k = s.exe.prog.Locals[u.Source][n]
		}
		if k == nil || k.Size == 0 || len(k.Also) > 0 {
			return true
		}
		f := s.replaced[k.Addr]
		return slices.ContainsFunc(stacks, func(t pause.Stack) bool {
			at := append(slices.Clone(t.At), t.Maybe...)
			return t.Lost || f == nil && span{k.Addr, k.Addr + k.Size}.in(at) || f != nil && f.has(at)
		})
	})
}

// linkAlone links a change that is all in one file.
func (s *Session) linkAlone(u *unit) (q *search, patches []*link.Patch, err error) {
	q = &search{Session: s, saved: []*unit{u}, mods: []*module{s.exe}, behind: [][]*part{{s.exe.parts[u.Source]}}, asked: map[string]bool{},
		parts: []link.Part{{Program: s.exe.prog, Changes: []link.Change{{Source: u.Source, New: u.last.file}}}}}
	if reasons := q.match(false); len(reasons) > 0 {
		return nil, nil, &link.Restart{Reasons: reasons}
	}
	q.adapt()
	s.exe.needs = nil
	defer s.unlink()
	patches, err = q.link(false)
	return q, patches, err
}

// nothingElse reports whether a patch has only new code for these functions.
func (s *Session) nothingElse(p *link.Patch, names []string) bool {
	if len(p.Inits)+len(p.ThreadLocals)+len(p.Writes)+len(p.Startup)+len(p.Added)+len(p.Fresh)+len(p.Kept)+len(p.Moved)+len(p.Behind)+len(p.Avoid)+
		len(p.Joined)+len(p.Moves)+len(p.Lost)+len(p.Idle)+len(p.Rivals)+len(p.Doubles)+len(p.Recast)+len(p.Nested)+len(p.Begun) > 0 || slices.ContainsFunc(p.Libs, func(n string) bool { return !s.exe.prog.Refers(n) }) {
		return false
	}
	var is []string
	for _, r := range slices.Concat(p.Redirects, p.Originals) {
		is = append(is, r.Name)
	}
	slices.Sort(is)
	return slices.Equal(is, names)
}

// confirm links what went in early once more, now that the whole program is
// known, and says what isn't the same. left is the memory after those patches.
func (s *Session) confirm(t *basis, left room) error {
	p := s.exe.prog
	defer s.exe.goOn(left)
	defer s.Until(context.WithoutCancel(s.ctx))() // a compile that is stopped says nothing
	var reasons []string
	for _, r := range t.early {
		if p.Unsure[r.u.Source] != nil && slices.ContainsFunc(reasons, func(why string) bool { return why == p.Unsure[r.u.Source].Why }) {
			continue
		}
		if why := s.repeat(r); why != "" {
			why = fmt.Sprintf("%s was patched before hcc knew the rest of the program, and that was wrong: %s", filepath.Base(r.u.Source), why)
			p.Unsure[r.u.Source] = &link.Unsure{Why: why}
			reasons = append(reasons, why)
		}
	}
	if len(reasons) > 0 {
		return &link.Restart{Reasons: reasons}
	}
	if len(t.early) > 0 {
		_, old := s.comparing(s.origins(nil))
		s.Conn.Forks.Check(old)
	}
	return nil
}

func (s *Session) repeat(r *quick) string {
	u, m := r.u, s.exe
	if m.parts[u.Source] == nil {
		return "the program has nothing of it"
	} else if why := m.prog.Unsure[u.Source]; why != nil {
		return why.Why
	}
	for _, v := range s.units {
		if v != u && slices.Contains(v.files(), u.Source) {
			return filepath.Base(v.Source) + " includes it"
		}
	}
	if why, err := s.against(m, u); err != nil {
		return err.Error()
	} else if why != "" {
		return why
	}
	last := u.last
	defer func() { u.last = last }()
	u.last = r.is
	m.goOn(r.left)
	q, patches, err := s.linkAlone(u)
	if err == nil {
		err = m.prog.Mark(patches[0])
	}
	var re *link.Restart
	if err = readable(err); errors.As(err, &re) {
		return strings.Join(re.Reasons, "; ")
	} else if errors.Is(err, agent.ErrGone) {
		return "" // the program ended
	} else if err != nil {
		return err.Error()
	}
	if !equal(r.patch, patches[0]) {
		return "it needs other code"
	}
	patches[0].Spend()
	patches[0].Commit()
	q.live(patches, q.by(patches), &Result{})
	return ""
}

// equal reports whether two patches bring the same code to the same places.
func equal(a, b *link.Patch) bool {
	same := func(a, b link.Redirect) bool {
		return a.At == b.At && a.Size == b.Size && a.Body == b.Body && a.ToSize == b.ToSize && a.Stub == b.Stub && a.Mark == b.Mark &&
			a.Name == b.Name && a.Source == b.Source && a.From == b.From && a.Was == b.Was && a.Is == b.Is
	}
	return a.CodeAddr == b.CodeAddr && a.DataAddr == b.DataAddr && bytes.Equal(a.Code, b.Code) && bytes.Equal(a.Data, b.Data) &&
		a.Unwind == b.Unwind && a.UnwindLen == b.UnwindLen && slices.Equal(a.Frames, b.Frames) &&
		slices.EqualFunc(a.Redirects, b.Redirects, same) && slices.EqualFunc(a.Originals, b.Originals, same)
}
