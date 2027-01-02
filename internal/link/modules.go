package link

import (
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

type Module struct {
	Header uint64 // where it starts. macOS: for a library

	Bound func(name string, own uint64) (uint64, error)

	TLSModule uint64 // its number for __tls_get_addr
	TLSBase   uint64 // what is added to the offsets of its thread-locals in Known.Addr
	Late      bool   // the thread pointer says nothing about its thread-locals
	Thread    func(name string) (module, offset uint64, err error)

	NewPool func(p *Program, need uint64) error // replaces both pools when there is none, or when one is too small
	Lasting bool                                // it is never unloaded, so others may use what is new in it
	Library bool

	Name    string // of a library
	Scope   Scope
	Loaded  uint64                // a number that grows with each library
	Exports bool                  // the program's functions and variables can be found by name
	Odd     bool                  // it doesn't export what it has as libraries usually do
	Binds   func() bool           // whether its calls of its own functions never go to another module, or nil
	New     bool                  // it was just loaded
	Kept    bool                  // it can't be unloaded any more, as others use something of it
	Near    func(p *Program) Bond // for two that dlopen loaded
	Under   func(p *Program) bool // whether the other one needs it, so that it stays as long
	Use     func(p *Program)      // is told that this module's new code uses something of another

	// Another returns who else has a new function or variable of this module,
	// or one that is gone from it, if the loader could take the other one.
	Another func(name string, gone bool) (string, error)
	First   bool // Linux: the loader takes the first module that has a name
}

type Part struct {
	*Program
	Changes []Change
}

func (p *Program) Link(changes []Change) (*Patch, error) {
	ps, err := Link([]Part{{p, changes}})
	if err != nil {
		return nil, err
	}
	return ps[0], nil
}

// Link prepares one save, in all modules or in none.
func Link(parts []Part) ([]*Patch, error) {
	return roomy(func() ([]*Patch, error) { return link(parts) })
}

// full is the error for a patch that needs more memory than its module has.
type full struct {
	*Program
	need uint64
}

func (*full) Error() string { return "the memory for new code is full" }

// roomy calls f again when a module that had too little memory has more.
func roomy[T any](f func() (T, error)) (T, error) {
	for {
		out, err := f()
		var m *full
		if !errors.As(err, &m) {
			return out, err
		}
		if m.NewPool == nil {
			return out, &Restart{Reasons: []string{m.Error()}}
		}
		if err := m.NewPool(m.Program, m.need); err != nil {
			return out, err
		}
	}
}

func link(parts []Part) ([]*Patch, error) {
	ls := linkers(parts)
	for _, l := range ls {
		l.checkArrived()
		l.lostHalf(l.changes)
		l.carry = l.move()
	}
	for _, l := range ls {
		l.compareAll()
	}
	for more := true; more; {
		follow(ls)
		more = false
		for _, l := range ls {
			more = l.refit() || more
		}
	}
	changed := map[*Known]bool{}
	for _, l := range ls {
		for _, c := range l.funcs {
			changed[c.k] = true
		}
	}
	for _, l := range ls {
		l.stale(changed)
	}
	for _, l := range ls {
		if len(l.order)+len(l.reasons) > 0 {
			l.check(l.changes, l.funcs)
		}
		l.checkInits(changed)
	}
	promises(ls, changed)
	return finish(ls)
}

// Copy prepares another copy of a function that a module has, compiled from the
// same source. Nothing calls it. It returns its address.
func Copy(mods []*Program, in *Program, source string, f *obj.File, a *obj.Atom) (patch *Patch, at uint64, err error) {
	patch, err = roomy(func() (*Patch, error) {
		patch, at, err = clone(mods, in, source, f, a)
		return patch, err
	})
	return patch, at, err
}

func clone(mods []*Program, in *Program, source string, f *obj.File, a *obj.Atom) (*Patch, uint64, error) {
	var parts []Part
	for _, p := range mods {
		parts = append(parts, Part{Program: p})
	}
	ls := linkers(parts)
	i := slices.Index(mods, in)
	pl := ls[i].load(f, source, a)
	follow(ls)
	ps, err := finish(ls)
	if err != nil {
		return nil, 0, err
	}
	for _, l := range ls {
		for _, o := range l.order {
			if o != pl && o.atom.Kind != obj.ROData {
				return nil, 0, fmt.Errorf("it needs its own copy of %s", o.atom.Name())
			}
		}
	}
	return ps[i], pl.addr, nil
}

// Room returns where n more bytes of code can go, and where a flag can.
func (p *Program) Room(n int) (code, flag uint64, err error) {
	code, err = roomy(func() (uint64, error) {
		code, flag = align(p.Code, p.Page), align(p.DataAt, 8)
		return code, p.enough(code+uint64(n), flag+8)
	})
	if err == nil {
		p.Code, p.DataAt = code+uint64(n), flag+8
	}
	return code, flag, err
}

// Extend adds code that calls of a function can be in, now that it's replaced.
func (p *Program) Extend(at uint64, s Span) {
	seen := map[*Known]bool{}
	for _, t := range append(slices.Collect(maps.Values(p.Locals)), p.Globals) {
		for _, k := range t {
			if k.Addr == at && k.jumps && !seen[k] {
				seen[k] = true
				k.spans = append(slices.Clip(k.spans), s)
			}
		}
	}
}

func (p *Program) linker() *linker {
	if p.Blocks == nil {
		p.Blocks = new(uint64)
	}
	blocks := *p.Blocks
	return &linker{Program: p, objects: map[string]*obj.File{}, patch: &Patch{},
		given: map[string]map[string]*Known{}, found: map[string]found{}, edited: map[*Known]bool{}, joints: map[string]*joint{}, lent: map[string]*joint{}, spent: map[*obj.File]map[*obj.Atom]bool{}, begins: map[*obj.File]map[*obj.Atom]bool{},
		placed: map[*obj.Atom]*place{}, slots: map[uint64]uint64{}, stubs: map[uint64]uint64{}, uses: map[string][]uint64{},
		externs: map[string]uint64{}, pairs: map[[2]uint64]uint64{}, described: map[[2]uint64]uint64{}, bound: map[*Known]uint64{},
		several: map[string]*place{}, apart: map[*obj.File]*obj.File{}, once: map[*obj.Atom]bool{}, blocks: &blocks, finds: map[uint64]bool{},
		moved: map[*Known]string{}, leave: map[uint64][][2]uint64{}}
}

func linkers(parts []Part) []*linker {
	var ls []*linker
	for i, p := range parts {
		l := p.linker()
		l.index, l.changes = i, p.Changes
		l.refuseUnsure()
		l.arrange()
		ls = append(ls, l)
	}
	for i, l := range ls {
		if j := slices.IndexFunc(ls, func(o *linker) bool { return o.Blocks == l.Blocks }); j < i {
			l.blocks = ls[j].blocks
		}
		l.peers = slices.DeleteFunc(slices.Clone(ls), func(p *linker) bool { return p == l })
	}
	return ls
}

// follow loads what the changed functions need and the program doesn't have.
func follow(ls []*linker) {
	for slices.ContainsFunc(ls, func(l *linker) bool { return l.seen < len(l.order) }) {
		for _, l := range ls {
			l.follow()
		}
	}
}

// finish makes patches that replace functions, unless there is a reason not to.
func finish(ls []*linker) ([]*Patch, error) {
	re := &Restart{}
	checkJoints(ls)
	for _, l := range ls {
		l.refuseLost()
		l.refuseMoved()
		for _, r := range l.reasons {
			if !slices.Contains(re.Reasons, r) {
				re.Reasons = append(re.Reasons, r)
			}
		}
		re.Also = append(re.Also, l.also...)
		if !l.Library {
			re.Missing = l.missing
		}
		re.Broken = re.Broken || l.twice || len(l.missing) > 0
	}
	if len(re.Reasons) > 0 {
		return nil, re
	}
	for _, step := range []func(*linker) error{(*linker).layout, (*linker).relocate} {
		for _, l := range ls {
			if len(l.order) == 0 {
				continue
			}
			if err := step(l); err != nil {
				return nil, err
			}
		}
	}
	for _, l := range ls {
		l.borrow()
		for _, pl := range l.order {
			for _, g := range pl.guests {
				g.in.patch.keeps = append(g.in.patch.keeps, func() { g.in.adopt(g.file, g.atom, pl.addr) })
			}
		}
	}
	var out []*Patch
	for _, l := range ls {
		l.finish()
		out = append(out, l.patch)
	}
	return out, nil
}

// at is where references go: the loader may have taken another module's copy.
func (l *linker) at(k *Known, off uint64) (uint64, error) {
	if k.Bind == "" {
		return k.Addr + off, nil
	}
	v, ok := l.bound[k]
	if !ok {
		var err error
		if v, err = l.Bound(k.Bind, k.Addr); err != nil {
			return 0, err
		}
		l.bound[k] = v
	}
	return v + off, nil
}

// refuseMoved finds what would go on using another module's variable, or table
// of virtual functions, where it was before it moved.
func (l *linker) refuseMoved() {
	names := map[string]bool{}
	for _, p := range l.peers {
		maps.Copy(names, p.anew)
		for k, n := range p.moved {
			names[n] = names[n] || p.Globals[n] == k
		}
	}
	maps.DeleteFunc(names, func(n string, shared bool) bool {
		k := l.Globals[n]
		return !shared || k != nil && (l.moved[k] != "" || l.own(k))
	})
	if len(names) == 0 {
		return
	}
	for _, f := range l.objects {
		for _, a := range f.Atoms {
			for _, r := range a.Relocs {
				if s := r.Sym; s != nil && names[s.Name] && (s.Atom == nil || s.Global) {
					l.reason("%s has moved, and another part of the program uses it too", s.Name)
				}
			}
		}
	}
}

// own reports whether the module uses its own copy of something.
func (l *linker) own(k *Known) bool {
	at, err := l.at(k, 0)
	return err == nil && at == k.Addr && !k.Shared
}

// theirs returns the other module's copy that the loader has taken instead.
func (l *linker) theirs(k *Known, name string) (*linker, *Known) {
	at, err := l.at(k, 0)
	for _, p := range l.peers {
		if o := p.Globals[name]; err == nil && o != nil && o.Addr == at {
			return p, o
		}
	}
	return nil, nil
}

// Promote finds shared symbols that some linkers list as statics, because the
// library doesn't export them.
func (p *Program) Promote(source string, f *obj.File) {
	for n, s := range f.Defs {
		if k := p.Locals[source][n]; k != nil && s.Global && p.Globals[n] == nil {
			p.Globals[n] = k
			delete(p.Locals[source], n)
		}
	}
}

// common returns where a new variable is, if other modules have it too.
func (l *linker) common(s *obj.Sym) (at uint64, ok bool, err error) {
	if !visible(s) || !l.First {
		return 0, false, nil
	}
	return l.beyond(s.Name, true)
}

// beyond looks for something new in other modules, or only in those that the
// loader looks into before this one.
func (l *linker) beyond(name string, before bool) (uint64, bool, error) {
	for _, p := range l.peers {
		if !p.Lasting || before && p.index > l.index {
			continue
		}
		if k := p.Globals[name]; k != nil {
			if _, block := blockOffset(k.Addr); k.Added && !block || !k.TLS && before && l.Lasting && !p.hides(name) {
				return k.Addr, true, nil
			}
			continue // it isn't exported
		}
		for src, f := range p.objects {
			d := f.Defs[name]
			if d == nil || !d.Global || d.Hidden || d.Atom == nil || d.Atom.Kind == obj.TLS {
				continue
			}
			if d.Picks {
				return 0, false, picked(name)
			}
			if (d.Atom.Kind == obj.Data || d.Atom.Kind == obj.BSS) && p.absent[src][d.Atom.Name()] {
				return 0, false, lostError(name)
			}
			at, err := p.settle(&place{file: f, source: src}, d.Atom)
			return at + d.Off, true, err
		}
	}
	return 0, false, nil
}

// target is resolve for all references but those that pair is about.
func (l *linker) target(pl *place, s *obj.Sym, r obj.Reloc, unwind bool) (uint64, error) {
	if !r.Kind.ThreadLocal() {
		return l.resolve(pl, s, r, unwind)
	}
	module, off, err := l.thread(pl, s, r)
	if err == nil && module == blockModule {
		return off | inBlock, nil
	}
	at, ok := l.fixed(module, off)
	if err == nil && !ok {
		err = fmt.Errorf("hcc doesn't know where the thread-local variable %s of a library is", s.Name)
	}
	return at, err
}

// fixed returns a thread-local's offset from the thread pointer, if it's the same in all
// threads.
func (l *linker) fixed(module, off uint64) (uint64, bool) {
	if l.TLSModule == 0 && l.tlsRoom.Module != 0 && module == l.tlsRoom.Module {
		return l.tlsRoom.Base + off, true
	}
	return l.TLSBase + off, module == l.TLSModule && !l.Late
}

// pair reports whether a reference is to a thread-local's module and offset.
func pair(k obj.RelocKind) bool {
	return k == obj.TLSPair32 || k == obj.TLSModule32 || k == obj.TLSOff32 || k == obj.TLSPairPage21 || k == obj.TLSPairOff12 || described(k)
}

// described reports whether a reference is to a thread-local's descriptor.
func described(k obj.RelocKind) bool {
	return k == obj.TLSDescPage21 || k == obj.TLSDescOff12 || k == obj.TLSDescCall
}

func (l *linker) thread(pl *place, s *obj.Sym, r obj.Reloc) (module, offset uint64, err error) {
	if l.whole != nil {
		if it, _, _ := l.whole.target(s); it != nil {
			at, err := l.whole.resolve(pl, s, r, false)
			if err != nil {
				return 0, 0, err
			}
			return l.block(s, at)
		}
	}
	name, k := s.Name, l.Globals[s.Name]
	var f *obj.File
	var source string
	var d *obj.Sym
	if s.Atom != nil {
		o, t := l.origin(pl, s.Atom)
		f, source, d = o.file, o.source, &obj.Sym{Atom: t}
		name, k = t.Name(), l.find(source, t)
	} else if k == nil || l.moved[k] != "" || l.outlived[name] {
		k = nil
		in := l.source(name, true)
		if in.err != nil {
			if off, ok, err := l.beyondThread(name); ok || err != nil {
				return blockModule, off + s.Off, err
			}
			return 0, 0, in.err
		}
		if source = in.file; source != "" {
			f = l.file(source)
			d = f.Defs[name]
			if was := l.find(source, d.Atom); was != nil && was.FP != dropped {
				k, s = was, &obj.Sym{Name: name, Off: d.Off} // under another name
			}
		}
	}
	switch {
	case k == nil && d != nil:
		if o, in, err := l.livingThreadLocal(d.Atom); err != nil {
			return 0, 0, err
		} else if o != nil {
			l.use(in)
			if off, ok := blockOffset(o.Addr); ok {
				return blockModule, off + d.Off + s.Off, nil
			}
			return in.TLSModule, o.Addr - in.TLSBase + d.Off + s.Off, nil
		}
		v, err := l.newThreadLocal(f, source, d.Atom)
		return blockModule, v&^inBlock + d.Off + s.Off, err
	case k == nil || k.Bind != "":
		module, offset, err = l.Thread(name)
		return module, offset + s.Off, err
	}
	if off, ok := blockOffset(k.Addr); ok {
		return blockModule, off + s.Off, nil
	}
	return l.block(s, k.Addr+s.Off)
}

// block returns the module and the offset of a thread-local that has the same place from
// the thread pointer in every thread.
func (l *linker) block(s *obj.Sym, at uint64) (module, offset uint64, err error) {
	if l.TLSModule == 0 && l.tlsRoom.Module != 0 {
		return l.tlsRoom.Module, at - l.tlsRoom.Base, nil
	} else if l.TLSModule == 0 && l.whole != nil && runtime.GOARCH == "amd64" {
		return 0, 0, fmt.Errorf("new thread-local variable: %s", s.Name)
	}
	return l.TLSModule, at - l.TLSBase, nil
}

func (l *linker) applyPair(pl *place, r obj.Reloc, at uint64) error {
	module, off, err := l.thread(pl, r.Sym, r)
	if err != nil {
		return err
	}
	if module == blockModule && r.Kind != obj.TLSOff32 && !described(r.Kind) {
		call, _ := finder(pl.atom, r)
		l.finds[at-r.Off+call] = true
	}
	switch r.Kind {
	case obj.TLSDescCall:
		return nil
	case obj.TLSDescPage21, obj.TLSDescOff12:
		d, err := l.threadDescriptor(module, off+uint64(r.Add))
		if err != nil {
			return err
		}
		return l.pageOrOffset(r, at, d)
	case obj.TLSPairPage21, obj.TLSPairOff12:
		return l.pageOrOffset(r, at, l.pair(module, off+uint64(r.Add)))
	case obj.TLSOff32:
		return l.put32(at, int64(off)+r.Add)
	case obj.TLSModule32:
		off = 0
	}
	return l.put32(at, int64(l.pair(module, off)+uint64(r.Add)-at))
}

// threadDescriptor returns the address of what arm64 code finds a thread-local with: a
// function of the agent, a module, and an offset there. The function takes module 0 for the
// offset from the thread pointer.
func (l *linker) threadDescriptor(module, off uint64) (uint64, error) {
	if module != blockModule {
		if at, ok := l.fixed(module, off); ok {
			module, off = 0, at
		}
	}
	key := [2]uint64{module, off}
	if a, ok := l.described[key]; ok {
		return a, nil
	}
	find, err := l.agent()
	if err == nil && find == 0 {
		err = errors.New("the agent can't find thread-local variables")
	}
	if err != nil {
		return 0, err
	}
	l.patch.Data = pad(l.patch.Data, 16)
	a := l.patch.DataAddr + uint64(len(l.patch.Data))
	l.patch.Data = le.AppendUint64(le.AppendUint64(le.AppendUint64(l.patch.Data, find), module), off)
	l.described[key] = a
	return a, nil
}

func (l *linker) pair(module, off uint64) uint64 {
	key := [2]uint64{module, off}
	if a, ok := l.pairs[key]; ok {
		return a
	}
	l.patch.Data = pad(l.patch.Data, 16)
	a := l.patch.DataAddr + uint64(len(l.patch.Data))
	l.patch.Data = le.AppendUint64(le.AppendUint64(l.patch.Data, module), off)
	l.pairs[key] = a
	return a
}
