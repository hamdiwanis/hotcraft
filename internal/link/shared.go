package link

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Scope says how a module came into the program, and with that where the
// loader looks for what it defines.
type Scope uint8

const (
	Main   Scope = iota
	Linked       // a library that the program is linked with
	Needed       // one that only other libraries need
	Opened       // by dlopen
	Global       // by dlopen with RTLD_GLOBAL, or LD_PRELOAD
)

// Bond says whether a new build would have two modules use one copy of
// something weak that both define.
type Bond uint8

const (
	Two Bond = iota
	One
	Doubtful
)

func (l *linker) bond(p *linker, s *obj.Sym) Bond {
	if l.Odd || p.Odd {
		return Doubtful
	}
	if l.Scope > p.Scope {
		l, p = p, l
	}
	has := func(is func(*linker) bool) bool {
		return is(l) || is(p) || slices.ContainsFunc(l.peers, func(q *linker) bool { return is(q) && q.has(s.Name) })
	}
	switch {
	case has(func(q *linker) bool { return q.Scope == Main && q.Exports || q.Scope == Linked }):
		return One // the linker exports the program's copy if a library has one
	case has(func(q *linker) bool { return q.Scope == Needed }):
		if l.Scope == Main {
			return Doubtful // not all linkers look at those
		}
		return One
	case l.Scope == Main:
		return Two
	case !l.First:
		return Doubtful
	case s.Unique && l.unique(s.Name) && p.unique(s.Name):
		return One
	case l.Scope == Global && p.Scope == Global || p.Scope == Global && p.Loaded < l.Loaded:
		return One
	case l.Near != nil:
		return l.Near(p.Program)
	}
	return Two
}

func visible(s *obj.Sym) bool { return s != nil && s.Atom != nil && s.Global && !s.Hidden }

// visible finds a module's definition of what others may use too.
func (l *linker) visible(name string) (s *obj.Sym, f *obj.File, source string) {
	look := func(src string, g *obj.File) {
		if d := g.Defs[name]; visible(d) && (s == nil || src < source) {
			s, f, source = d, g, src
		}
	}
	for src, g := range l.objects {
		look(src, g)
	}
	for _, src := range l.patch.Joined {
		look(src, l.shelf[src])
	}
	return s, f, source
}

func (l *linker) has(name string) bool {
	if l.Globals[name] != nil {
		return !l.hides(name)
	}
	s, _, _ := l.visible(name)
	return s != nil
}

func (l *linker) unique(name string) bool {
	s, _, _ := l.visible(name)
	return s == nil || s.Unique
}

func (l *linker) hides(name string) bool {
	for _, f := range l.objects {
		if d := f.Defs[name]; d != nil && d.Global && d.Hidden {
			return true
		}
	}
	return false
}

func (l *linker) title() string { return cmp.Or(l.Name, "the program") }

func (l *linker) stays() bool { return l.Scope < Opened || l.Lasting || l.Kept }

// joint is what modules share, or why they can't.
type joint struct {
	at  uint64
	pl  *place // or this, if it is new
	err error
}

func (j *joint) addr() uint64 {
	if j.pl != nil {
		return j.pl.addr
	}
	return j.at
}

// guest is a module that uses what was loaded into another one, instead of an
// atom of its own.
type guest struct {
	in   *linker
	file *obj.File
	atom *obj.Atom
}

// living finds the copy in another module that this one's references would go to
// after a new build.
func (l *linker) living(s *obj.Sym) (k *Known, in *linker, at uint64, err error) {
	for _, p := range l.peers {
		o := p.Globals[s.Name]
		if o == nil || o.TLS != (s.Atom.Kind == obj.TLS) || p.moved[o] != "" || p.hides(s.Name) {
			continue
		}
		switch l.bond(p, s) {
		case Doubtful:
			return nil, nil, 0, l.doubt(p, s)
		case Two:
			continue
		}
		v := o.Addr
		if !o.TLS {
			if v, err = p.at(o, 0); err != nil {
				return nil, nil, 0, err
			}
		}
		if k != nil && v != at {
			return nil, nil, 0, twice(in, p, s.Name)
		}
		if k == nil {
			k, in, at = o, p, v
		}
	}
	return k, in, at, nil
}

func (l *linker) doubt(p *linker, s *obj.Sym) error {
	if l.index > p.index {
		l, p = p, l
	}
	return fmt.Errorf("hcc can't tell whether a new build would have one %s for %s and %s, or two", s.Name, l.title(), p.title())
}

func twice(a, b *linker, name string) error {
	if a.index > b.index {
		a, b = b, a
	}
	return fmt.Errorf("%s and %s each have a %s of their own, and a new build would have only one", a.title(), b.title(), name)
}

// lend makes sure that another module can use what is in this one.
func (l *linker) lend(to *linker, s *obj.Sym) error {
	switch {
	case l.stays() || l.Under != nil && l.Under(to.Program):
	case s.Unique: // the loader never unloads a library with one that is in use
		l.patch.Stays = true
	default:
		return fmt.Errorf("another library would use %s of %s, which the program can close", s.Name, l.title())
	}
	return nil
}

func (l *linker) use(p *linker) {
	if l.Use != nil && p != l {
		l.Use(p.Program)
	}
}

// joined returns where a new variable or class description is, of which the
// loader would have several modules use one copy.
func (l *linker) joined(pl *place, t *obj.Atom) (uint64, error) {
	s := t.Names[0]
	j := l.joints[s.Name]
	if j == nil {
		var err error
		if j, err = l.joinUp(pl, t, s); err != nil {
			j = &joint{err: err}
		}
		l.joints[s.Name] = j
	}
	return j.addr(), j.err
}

func (l *linker) joinUp(pl *place, t *obj.Atom, s *obj.Sym) (*joint, error) {
	k, in, at, err := l.living(s)
	if err != nil {
		return nil, err
	}
	if k != nil {
		l.use(in)
		l.patch.keeps = append(l.patch.keeps, func() {
			k.Shared = true
			l.adopt(pl.file, t, at)
		})
		return &joint{at: at}, in.lend(l, s)
	}
	if t.Kind != obj.ROData {
		at, err := l.lookup(s.Name)
		if err != nil {
			return nil, err
		}
		if at != 0 && !slices.ContainsFunc(l.peers, func(p *linker) bool { k := p.Globals[s.Name]; return k != nil && k.Addr == at }) {
			return &joint{at: at}, nil
		}
	}
	home, err := l.home(s)
	if err != nil {
		return nil, err
	}
	if t.Kind != obj.ROData && l.absent[pl.source][s.Name] {
		return nil, lostError(s.Name)
	}
	by, f, source, a := l, pl.file, pl.source, t
	if d, g, src := home.visible(s.Name); home != l && d != nil && d.Atom.Kind != obj.Text {
		by, f, source, a = home, g, src, d.Atom
	}
	first := home.several[s.Name] == nil
	to := home.load(f, source, a)
	if first && by != home {
		to.by = by
	}
	if home != l {
		l.use(home)
		l.placed[t] = to
		to.guests = append(to.guests, guest{l, pl.file, t})
	}
	return &joint{pl: to}, nil
}

// home returns the module for something new.
func (l *linker) home(s *obj.Sym) (*linker, error) {
	all := []*linker{l}
	for _, p := range l.peers {
		d, _, src := p.visible(s.Name)
		if d == nil {
			continue
		}
		switch l.bond(p, s) {
		case Doubtful:
			return nil, l.doubt(p, s)
		case One:
			if p.absent[src][s.Name] && s.Atom.Kind != obj.Text && s.Atom.Kind != obj.ROData {
				return nil, lostError(s.Name)
			}
			all = append(all, p)
		}
	}
	if s.Atom.Kind != obj.Text && slices.ContainsFunc(all, func(p *linker) bool { return p.Scope == Linked }) {
		// Code of the program itself may only reach what is near.
		if i := slices.IndexFunc(l.peers, func(p *linker) bool { return p.Scope == Main }); i >= 0 {
			return l.peers[i], nil
		}
	}
	slices.SortFunc(all, func(a, b *linker) int { return cmp.Compare(a.index, b.index) })
	var why error
	for _, home := range all {
		var err error
		for _, p := range all {
			if p != home && err == nil {
				err = home.lend(p, s)
			}
		}
		if err == nil {
			return home, nil
		}
		why = cmp.Or(why, err)
	}
	return nil, why
}

// adopt records another module's copy as this one's.
func (l *linker) adopt(f *obj.File, a *obj.Atom, at uint64) {
	kind := a.Kind
	if kind == obj.ROData {
		kind = obj.Data
	}
	for _, n := range a.Names {
		if n.Global {
			l.Globals[n.Name] = &Known{Addr: at + n.Off, Size: a.Size, FP: f.Fingerprint(a), Kind: kind, TLS: a.Kind == obj.TLS, Added: true, Shared: true}
		}
	}
}

// joins reports whether something new could be one copy for several modules.
// Constants keep a copy in each: only their addresses differ.
func (l *linker) joins(a *obj.Atom) bool {
	return len(a.Names) > 0 && a.Names[0].Weak && visible(a.Names[0]) && (a.Kind == obj.Data || a.Kind == obj.BSS || obj.IsVTable(a.Name()) || obj.IsTypeInfo(a.Name()))
}

// points reports whether a reference may give the program a pointer to a function
// that other modules can have too. Nobody compares those in a virtual table.
func (l *linker) points(from *obj.Atom, r obj.Reloc, t *obj.Atom) bool {
	return len(l.peers) > 0 && r.Sub == nil && r.Kind != obj.Diff32 && r.Kind != obj.Diff64 && !from.Calls(r) &&
		!obj.IsVTable(from.Name()) && len(t.Names) > 0 && t.Names[0].Weak && visible(t.Names[0])
}

// address returns the address that all modules see of a new function, so that
// it can be compared, or nil if that is the module's own copy. Calls go there.
func (l *linker) address(t *obj.Atom) *joint {
	s := t.Names[0]
	j, ok := l.lent[s.Name]
	if !ok {
		var err error
		if j, err = l.pointer(s); err != nil {
			j = &joint{err: err}
		}
		l.lent[s.Name] = j
	}
	return j
}

func (l *linker) pointer(s *obj.Sym) (*joint, error) {
	at, in, err := l.lender(s)
	if err != nil {
		return nil, err
	}
	own := l.borrowed[s.Name]
	if k := l.Globals[s.Name]; own == 0 && k != nil {
		own = k.Addr
	}
	switch {
	case in != nil && own != 0 && own != at:
		return nil, twice(l, in, s.Name)
	case in != nil && own == 0:
		l.use(in)
		return &joint{at: at}, in.lend(l, s)
	case l.borrowed[s.Name] != 0:
		return &joint{at: own}, nil
	case own != 0:
		return nil, nil
	}
	home, err := l.home(s)
	if err != nil || home == l {
		return nil, err
	}
	d, f, src := home.visible(s.Name)
	if d.Picks {
		return nil, picked(s.Name)
	}
	l.use(home)
	return &joint{pl: home.load(f, src, d.Atom)}, nil
}

// lender returns the address of a function that other modules have already.
func (l *linker) lender(s *obj.Sym) (at uint64, in *linker, err error) {
	for _, p := range l.peers {
		k := p.Globals[s.Name]
		if k == nil || k.Picks || k.TLS || p.hides(s.Name) {
			continue
		}
		switch l.bond(p, s) {
		case Doubtful:
			return 0, nil, l.doubt(p, s)
		case Two:
			continue
		}
		v := p.borrowed[s.Name]
		if v == 0 {
			if v, err = p.at(k, 0); err != nil {
				return 0, nil, err
			}
		}
		if in != nil && v != at {
			return 0, nil, twice(in, p, s.Name)
		}
		at, in = v, p
	}
	return at, in, nil
}

// borrow notes which functions have an address in another module.
func (l *linker) borrow() {
	if len(l.peers) == 0 {
		return
	}
	for _, pl := range l.order {
		a := pl.atom
		if a.Kind != obj.Text || len(a.Names) == 0 || !a.Names[0].Weak || !visible(a.Names[0]) || l.lent[a.Name()] != nil || l.borrowed[a.Name()] != 0 || l.Globals[a.Name()] != nil {
			continue
		}
		s := a.Names[0]
		if at, in, err := l.lender(s); err == nil && in != nil {
			if in.stays() {
				l.use(in)
				l.lent[s.Name] = &joint{at: at}
			}
			continue
		}
		for _, p := range l.peers {
			if o := p.several[s.Name]; o != nil && p.index < l.index && p.stays() && l.bond(p, s) == One {
				l.use(p)
				l.lent[s.Name] = &joint{pl: o}
				break
			}
		}
	}
	for n, j := range l.lent {
		if j == nil || j.err != nil {
			continue
		}
		at := j.addr()
		l.patch.keeps = append(l.patch.keeps, func() {
			if l.borrowed == nil {
				l.borrowed = map[string]uint64{}
			}
			l.borrowed[n] = at
		})
	}
}

// checkBorrowed refuses to change a function if pointers to it lead to another
// module's copy, which stays as it is.
func (l *linker) checkBorrowed(name string) {
	at := l.borrowed[name]
	if at == 0 {
		return
	}
	for _, p := range l.peers {
		if k := p.Globals[name]; k != nil && k.Addr == at {
			if d, _, _ := p.visible(name); d != nil {
				return
			}
			l.reason("pointers to %s lead to the copy of %s, which doesn't have it any more", name, p.title())
			return
		}
	}
}

// checkArrived refuses a library with its own copy of what a patch has added to
// other modules, if a new build would have only one.
func (l *linker) checkArrived() {
	if !l.New {
		return
	}
	for _, p := range l.peers {
		for n, k := range p.Globals {
			o := l.Globals[n]
			if !k.Added || o == nil || o.Shared || o.Kind == obj.Text {
				continue
			}
			s, _, _ := l.visible(n)
			if s == nil || !s.Weak || s.Atom.Kind == obj.Text || s.Atom.Kind == obj.ROData {
				continue
			}
			switch l.bond(p, s) {
			case Doubtful:
				l.reason("%v", l.doubt(p, s))
			case One:
				if at, err := l.at(o, 0); err != nil || o.TLS || at != k.Addr {
					l.reason("%v", twice(p, l, n))
				}
			}
		}
	}
}

// checkJoints makes sure that no two modules get a copy of what they should
// share, as files that join the program can bring more.
func checkJoints(ls []*linker) {
	for _, l := range ls {
		for _, pl := range l.order {
			if a := pl.atom; l.joins(a) && !obj.IsVTable(a.Name()) && !obj.IsTypeInfo(a.Name()) {
				for _, p := range l.peers {
					if o := p.several[a.Name()]; o != nil && o != pl && p.index > l.index && l.bond(p, a.Names[0]) != Two {
						l.reason("%v", twice(l, p, a.Name()))
					}
				}
			}
		}
	}
}
