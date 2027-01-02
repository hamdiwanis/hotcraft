// Package link links changed functions into a running program. It works on
// addresses in that program, from outside it: the result is a list of bytes
// to write and functions to redirect.
package link

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

var le = binary.LittleEndian

// Known is something the program has: from its executable or from a patch.
type Known struct {
	Addr uint64   // in the process; for an ELF thread-local, its thread pointer offset or inBlock
	Size uint64   // 0 if unknown
	FP   string   // fingerprint of what is live; "" if no object describes it
	Kind obj.Kind // if FP isn't empty
	TLS  bool

	Picks  bool   // an ifunc: the code there picks the function to use
	Bind   string // the name that references find it by, if the loader may have taken another module's
	Open   bool   // a library exports it, so anybody may have looked it up
	Added  bool   // by a patch
	Shared bool   // other modules use it too, by a patch

	Also []string // other functions at the same address

	since int      // the patch that gave it a new address, or 0
	uses  []uint64 // while it isn't in the source: where its code found what it refers to, or nil

	jumps bool   // the function has been redirected
	spans []Span // where its latest code is then
}

// fits reports whether k can be what an atom of this kind stands for.
func (k *Known) fits(a *obj.Atom) bool {
	return k.FP == "" || (k.Kind == obj.Text) == (a.Kind == obj.Text) && (k.Kind == obj.TLS) == (a.Kind == obj.TLS)
}

// Program is what is known about the running program, or about a library that
// it has loaded.
type Program struct {
	Globals map[string]*Known
	Locals  map[string]map[string]*Known // by source file
	Objects map[string]*obj.File         // latest live object of each source file
	Next    map[string]*obj.File         // the same with the changes that are being linked, or nil
	Spare   map[string]*obj.File         // latest object of source files that the program has nothing of
	Fresh   map[string]bool              // which of those are new since the program was built
	Lookup  func(name string) (uint64, error)
	Partial map[string]bool // source files of which the program may use functions that aren't found in it

	Unsure    map[string]*Unsure          // source files that may not be what the program has
	Optimised map[string]bool             // source files that were compiled with optimisation
	Foreign   map[string]string           // and those that weren't compiled as expected, with a function that shows it
	Rebuilt   map[string]*Rebuilt         // and those of which the program has other code than hcc's options give
	Read      func(addr, n uint64) []byte // the program's own code
	taken     map[string]map[string]bool  // by source file: functions that the program may have pointers to
	ours      ranges                      // what the objects described when the program was built, as linked
	old       []retired                   // code that may still run
	written   map[uint64][]byte           // by address: the code of functions that patches added, with what comes after it
	plain     map[string]*plain           // source files that run without optimisation for now

	ExecStack bool // the program may run code on its stack

	left     map[uint64][][2]uint64     // by destructor: abandoned objects, which it must not touch
	anew     map[string]bool            // shared symbols that moved: the loader still finds the old ones
	absent   map[string]map[string]bool // by source file: what it had when the program was built, but isn't found
	past     past
	renewals int                        // patches that gave something a new address
	ran      map[string]map[string]bool // by source file: what ran to set up its globals
	tlsRoom  Threads                    // the room that the first thread-locals got at a restart
	orphans  map[string]bool            // variables of the program that no file defines anymore
	homeless map[string]string          // functions of the program that no file defines anymore, and the last that did
	waiting  map[string]bool            // coroutines that may still go on in old code
	adrift   map[string]holder          // variables that it still uses, but no file defines anymore, by id
	loose    map[string]string          // what was loaded from a new file that didn't go live then, and that file

	gone     map[string][]*kind           // by source file: unnamed types that aren't in it anymore
	twins    map[string]bool              // unnamed types that could be another just like them
	borrowed map[string]uint64            // functions of which pointers lead to another module's copy
	doubts   map[string]string            // by spare file: why its unnamed types can't get their numbers
	paired   map[string]map[string]string // by source file: unnamed types that were in another file, and that file

	Page            uint64
	Code, CodeEnd   uint64  // free part of the code pool
	DataAt, DataEnd uint64  // free part of the data pool
	Blocks          *uint64 // used part of the block for new thread-locals, of all modules
	JumpSize        uint64  // of the jump written over an old function
	Windows         bool
	Sizeless        bool // Mach-O: the symbols don't say how large something is

	// Holds says whether a variable still has this value, which it began with. Nil if the
	// program may use it at any time.
	Holds func(k *Known, value []byte) bool

	Module // what matters only if there are several
}

// Unsure is a source file whose code can't be matched with the program's.
type Unsure struct {
	Why  string
	File *obj.File // what it was at the build, or nil: then every save is refused
}

type Change struct {
	Source string
	New    *obj.File // nil if the file is gone
	Stray  bool      // a spare file to forget if it isn't needed
	Old    bool      // a spare file that was there when the program was built
	Keep   []string  // functions to load although nothing calls them
	Recast []string  // functions whose parameters or result changed
	Longer []string  // arrays with another number of elements
	Apart  *obj.File // the same with an init_priority for the Unsplit variables, or nil
	Why    string    // there is none

	// The program carries its objects over to a new layout. These variables
	// and vtables, which are objects of it or belong to it, start anew.
	Carry bool
	Fresh []*obj.Atom

	// Relies says for Deoptimize which old functions were fitted to registers
	// or to a stack that the ones they call leave alone. They must not be running.
	Relies func(name string) bool

	matched func() // what Match found, for when it's live
	taker   bool   // Match has added it
}

// Restart is the error for a save that can't be patched in.
type Restart struct {
	Reasons []string
	Also    []string // source files that weren't saved, where a change may help
	Missing []string // functions and variables that nothing defines, but a new file could
	Broken  bool     // something is missing or there twice
}

// Futile reports whether the program couldn't start with the change either.
func (r *Restart) Futile() bool { return r.Broken || len(r.Missing) > 0 }

func (r *Restart) Error() string { return "needs a restart: " + strings.Join(r.Reasons, "; ") }

type Redirect struct {
	At, To  uint64
	Size    uint64 // of the code at At, or 0
	Body    uint64 // the new function, if To isn't it
	ToSize  uint64 // its size
	Parts   []Span // what the compiler moved out of it
	Stub    uint64 // the code at To that sets the mark, or 0
	Mark    uint64 // a byte that becomes 1 when To is called
	Name    string
	Source  string // the file that the new code is from
	From    string // the one that the old code is from, if that may be another
	Was, Is string // fingerprints of the old code and the new
	Old     []byte // what the function was compiled to, without addresses
	Renewed map[uint64]int
}

type Patch struct {
	CodeAddr, DataAddr uint64
	Code, Data         []byte
	Unwind             uint64   // address of the unwind records in Data, 0 if none
	Taken              []uint64 // Windows: what new code refers to other than by calls, and isn't new
	UnwindLen          uint64
	ThreadLocals       []ThreadLocal
	Inits              []uint64 // functions that set up new globals: to run once, before the redirects
	Redirects          []Redirect
	Writes             []Write
	Startup            []Redirect // new functions that run before main, which nothing jumps to
	Added              []string   // new functions
	Fresh              []string   // new variables that are set up
	Kept               []string   // variables whose new initial value was not applied
	Values             []Value    // those of them that could have it
	Rehoused           []Value    // variables with a new place, which the program only reads
	Unset              []Unset    // those of them that may have no value yet
	Moved              []Moved    // constants with a new address
	Behind             []Moved    // variables with new memory, which start anew
	Avoid              []Span     // old code that no thread may be in, or return to, meanwhile
	Frames             []Frame
	Originals          []Redirect // functions that get their first bytes from the program's file back
	Stay               []string   // functions that Deoptimize couldn't replace
	Loaded             []*Loaded
	Joined             []string // files that the program had nothing of
	Moves              []Move
	Lost               []string // functions of the program that no file defines anymore
	Libs               []string // functions and variables found in a library
	Stays              bool     // the library must not be unloaded any more: another one uses something of it
	Idle               []string // new and changed functions that nothing in the program uses
	Doubles            []Double
	Unused             []string   // why this patch is of no use anymore if something has run since Holds
	Rivals             []Rival    // that the program has from elsewhere, or did without
	Recast             []Redirect // functions whose parameters or result changed: At, Name and Source
	Nested             []Redirect // likewise, those that weren't redirected because old code has other frames
	Begun              []string   // changed coroutines: those that began before go on in their old code
	Waiting            []Redirect // that code: At, Name, Source and Size

	recast []string // functions that weren't redirected: old callers need the old ones

	spend         func()
	keeps, commit []func()
}

// Keep records that Inits ran, so the program has the new code and variables
// even if nothing is redirected in the end.
func (p *Patch) Keep() {
	for _, f := range p.keeps {
		f()
	}
}

// Spend records that the patch was written to the program's memory. A part of
// the code pool can be written only once.
func (p *Patch) Spend() {
	if p.spend != nil {
		p.spend()
	}
}

// Frame says which unwind record describes a piece of code.
type Frame struct{ From, To, Record uint64 }

// Commit records that the patch is live.
func (p *Patch) Commit() {
	for _, f := range p.commit {
		f()
	}
}

type place struct {
	file   *obj.File
	source string
	atom   *obj.Atom
	addr   uint64
	block  uint64  // of a thread-local: its place in the block of each thread
	by     *linker // whose file it is from, if that isn't the module it is loaded into
	guests []guest // other modules that use it
	least  uint64  // room for a constant that was longer: the program may have an index into it
}

type linker struct {
	*Program
	objects  map[string]*obj.File         // latest, with this save's files
	shelf    map[string]*obj.File         // what the program has nothing of, with this save's files
	keep     map[string]Change            // of those
	given    map[string]map[string]*Known // what files got from another one, by name
	found    map[string]found
	outlived map[string]bool // variables that nothing has or uses, and a static one of that name goes on
	waits    []holder        // variables that no file has, for strand
	missing  []string
	tunes    []func()
	images   []valueImage
	grown    map[string]bool              // arrays that got a new place
	twice    bool                         // two files define the same
	bare     map[string]map[string]string // by source: its static symbols, by bare name
	aliases  map[uint64][]symbol          // by address
	edited   map[*Known]bool              // what this save changes
	idle     []*obj.Atom                  // functions that the program doesn't have
	reset    map[*obj.Atom]bool           // what starts anew
	patch    *Patch
	placed   map[*obj.Atom]*place
	order    []*place
	slots    map[uint64]uint64 // pointer value to the address of its slot
	stubs    map[uint64]uint64
	throws   uint64 // Windows: see thrower
	throwing []byte
	uses     map[string][]uint64 // the stubs of each source
	reasons  []string
	also     []string
	lost     []string               // variables that the program should have
	moved    map[*Known]string      // what starts anew, by its old copy
	leave    map[uint64][][2]uint64 // new entries for Program.left
	carry    bool                   // the program carries objects over
	externs  map[string]uint64
	several  map[string]*place // what several files may have, by name
	joints   map[string]*joint // what other modules may have too, by name
	lent     map[string]*joint // functions of which they may have the address

	apart  map[*obj.File]*obj.File // from Change.Apart to New
	inits  []*place
	once   map[*obj.Atom]bool // code that only runs now
	spent  map[*obj.File]map[*obj.Atom]bool
	begins map[*obj.File]map[*obj.Atom]bool
	blocks *uint64
	finds  map[uint64]bool // calls that find a new thread-local

	changes []Change // of files that the program has; those of files that are gone have an empty one

	index int                  // the loader looks into the first module first
	peers []*linker            // for the other modules
	seen  int                  // how many of order had their references looked at
	pairs map[[2]uint64]uint64 // module and offset of a thread-local to the address of its slot
	// The same for the descriptors of arm64.
	described map[[2]uint64]uint64
	bound     map[*Known]uint64 // where references to Known.Bind go
	funcs     []swap
	retired   []retired
	begun     []swap // the old functions of changed coroutines
	whole     *whole // set if the program hasn't begun
}

func (p *Program) table(source string, global bool) map[string]*Known {
	if global {
		return p.Globals
	}
	t := p.Locals[source]
	if t == nil {
		t = map[string]*Known{}
		p.Locals[source] = t
	}
	return t
}

func (p *Program) find(source string, a *obj.Atom) *Known {
	if a.Kind == obj.Text && obj.IsStartup(a.Name()) {
		return nil // the name only says how many come before it
	}
	return p.named(source, a)
}

func (p *Program) named(source string, a *obj.Atom) (out *Known) {
	for _, n := range a.Names {
		if k := p.table(source, n.Global)[n.Name]; k != nil && k.fits(a) && (out == nil || out.FP == dropped) {
			out = k
		}
	}
	return out
}

// Function is one that the program has.
type Function struct {
	Names []*obj.Sym
	Code  []byte // without addresses
	*Known
}

// Functions returns the functions of a source file that the program has.
func (p *Program) Functions(source string) (out []Function) {
	for _, a := range p.Objects[source].Atoms {
		if a.Kind == obj.Text {
			if k := p.find(source, a); k != nil {
				out = append(out, Function{a.Names, a.Data, k})
			}
		}
	}
	return out
}

// was includes what a file got from another one, or from itself under another
// name.
func (l *linker) was(source string, a *obj.Atom) *Known {
	if k := l.given[source][a.Name()]; k != nil {
		return k
	}
	k := l.Program.find(source, a)
	if len(l.outlived) > 0 && k != nil && slices.ContainsFunc(a.Names, func(n *obj.Sym) bool { return n.Global && l.outlived[n.Name] && l.Globals[n.Name] == k }) {
		return nil
	}
	return k
}

func (l *linker) present(source string, s *obj.Sym) *Known {
	if s == nil {
		return nil
	} else if s.Atom != nil {
		return l.was(source, s.Atom)
	} else if k := l.given[""][s.Name]; k != nil {
		return k
	} else if l.outlived[s.Name] {
		return nil
	}
	return l.Globals[s.Name]
}

// find leaves out what this save moves.
func (l *linker) find(source string, a *obj.Atom) *Known {
	k := l.was(source, a)
	if l.moved[k] != "" {
		return nil
	}
	return k
}

// Baseline records what the program's own code looks like, from an object
// compiled from the sources it was built from.
func (p *Program) Baseline(source string, f *obj.File) {
	p.Objects[source] = f
	if p.absent == nil {
		p.absent, p.ran = map[string]map[string]bool{}, map[string]map[string]bool{}
	}
	p.ran[source] = runs(f)
	p.absent[source] = map[string]bool{}
	p.point(source, f.Pointed())
	if p.Windows && p.Read != nil {
		p.learn(source, f)
	}
	for _, a := range f.Atoms {
		for _, n := range a.Names {
			t := p.table(source, n.Global)
			if n.Raw != "" {
				if k := t[n.Raw]; k != nil {
					t[n.Name] = k
					delete(t, n.Raw)
				}
			}
			if k := t[n.Name]; k != nil {
				fp := f.Fingerprint(a)
				if k.FP != "" && k.FP != fp && n.Weak {
					fp = "unsure" // another file has another one
				}
				k.FP, k.Kind = fp, a.Kind
				if k.Size == 0 && a.Kind == obj.Text && a.Size < p.JumpSize {
					k.Size = a.Size // assembly may not say
				}
			}
		}
		if a.Name() != "" && p.find(source, a) == nil {
			p.absent[source][a.Name()] = true
		}
	}
	for n, s := range f.Defs {
		if k := p.table(source, s.Global)[n]; k != nil && !k.TLS && s.Atom != nil {
			p.ours = append(p.ours, old{from: k.Addr, to: k.Addr + max(k.Size, 1), name: n})
		}
	}
}

func (l *linker) refuseUnsure() {
	l.changes = slices.DeleteFunc(slices.Clone(l.changes), func(c Change) bool {
		u := l.Unsure[c.Source]
		if u == nil {
			return false
		}
		if c.New == nil {
			return true
		}
		if u.File != nil {
			if pairs, why := obj.Same(u.File, c.New); why == "" && len(pairs) == 0 {
				return true
			}
		}
		l.reason("%s", u.Why)
		return true
	})
}

// compareAll finds out what the program needs new versions of.
func (l *linker) compareAll() {
	l.checkRows()
	moves, saved := l.moves(), map[string]bool{}
	for _, c := range l.changes {
		saved[c.Source] = true
		l.startup(c)
	}
	for _, t := range moves {
		if f := l.file(t.source); t.k.FP != f.Fingerprint(t.atom) || t.from != t.source && !l.current(t.k, t.from, t.source, t.atom) {
			l.edit(t.k, t.from, t.source, f, t.atom)
		}
	}
	if !l.carry {
		l.coroutines()
	}
	for _, n := range slices.Sorted(maps.Keys(l.waiting)) {
		if l.carry {
			l.reason("a layout changed, and a coroutine that waits may still use the old one: %s", n)
		}
	}
	if l.carry && len(l.patch.Moves) > 0 {
		l.reason("a layout changed, and functions or variables moved to another file in the same save")
	}
	for _, c := range l.changes {
		old := l.Objects[c.Source]
		if l.objects[c.Source] == nil {
			l.checkGone(c.Source, old, c.New)
			l.checkCollected(c.Source, old, c.New)
			continue
		}
		if l.Optimised[c.Source] {
			l.renumbered(c.Source, old, c.New)
		}
		had := len(l.reasons)
		if l.checkOdd(c.Source, old, c.New); len(l.reasons) == had {
			l.checkCollected(c.Source, old, c.New)
		}
		l.checkStack(old, c.New)
		l.nested(c.Source, old, c.New)
		for _, a := range c.New.Atoms {
			l.compare(c.Source, c.New, a)
		}
	}
	for _, c := range l.changes {
		for _, n := range c.Longer {
			if !l.grown[n] {
				l.reason("%s", TypeChanged(n))
			}
		}
	}
	for _, u := range l.users(saved) {
		l.change(l.was(u.source, u.atom), u.source, u.source, u.file, u.atom)
	}
	for _, tune := range l.tunes {
		tune()
	}
	for _, c := range l.changes {
		l.hooks(c)
	}
}

// compare finds out whether the program needs a new version of what a file has,
// and whether it can have one.
func (l *linker) compare(source string, f *obj.File, a *obj.Atom) {
	if a.Name() == "" || a.Kind == obj.Text && (obj.IsStartup(a.Name()) || obj.IsPart(a.Name())) || l.copied(source, a) {
		return
	}
	l.checkKind(source, a)
	fp := f.Fingerprint(a)
	k := l.was(source, a)
	if a.Kind == obj.Text && l.borrowed[a.Name()] != 0 && l.oldFP(source, a.Name()) != fp {
		l.checkBorrowed(a.Name())
	}
	if k == nil {
		k = l.inherit(source, source, a)
	}
	if k == nil && a.Kind == obj.Text && l.oldFP(source, a.Name()) != fp {
		if l.Partial[source] && l.absent[source][a.Name()] {
			l.reason("the program has no copy of %s that can be replaced", a.Name())
		}
		if !a.Names[0].Weak && l.objects[source] != nil && !isThreadInit(a) && !strings.HasPrefix(strings.TrimLeft(a.Name(), "_"), "ZTW") && !l.setsUp(f)[a] {
			l.idle = append(l.idle, a)
		}
	}
	if l.rival(source, f, a, fp) || k == nil || l.moved[k] != "" || l.fromLibrary(source, a, k, fp) {
		return
	}
	if k.FP == dropped {
		l.reason("%s stands for something else now (an alias)", a.Name())
		return
	}
	if l.grow(source, f, a, k) {
		return
	}
	if l.carry && a.Kind != obj.Text {
		l.checkSize(source, a)
	}
	l.checkPlace(k, source, a)
	if l.twin(source, f, a, fp) || k.FP == fp && l.current(k, source, source, a) || l.edited[k] || l.same(source, a, fp) && !l.unveils(source, a) {
		return
	}
	switch {
	case a.Kind == obj.Text:
		l.edit(k, source, source, f, a)
	case obj.IsVTable(a.Name()):
		l.reason("the virtual functions of a class changed: %s", a.Name())
	case obj.IsTypeInfo(a.Name()):
		l.reason("the base classes of a class changed: %s", a.Name())
	case l.carry && a.Kind == obj.Data:
		l.reason("the initial value of %s changed, perhaps because of the new layout", a.Name())
	case a.Kind == obj.Data && l.labelsMoved(source, a, f):
		l.patch.commit = append(l.patch.commit, func() { k.FP = fp })
	case a.Kind == obj.Data || a.Kind == obj.BSS || a.Kind == obj.TLS:
		l.edited[k] = true
		l.checkUnset(source, f, a)
		l.tunes = append(l.tunes, func() { l.tune(source, f, a, k) })
		l.patch.Kept = append(l.patch.Kept, strings.TrimSuffix(a.Name(), tlvInit))
		l.patch.commit = append(l.patch.commit, func() { k.FP = fp })
	case a.Kind == obj.ROData:
		l.moveConst(f, source, a, k)
	}
}

// edit is change for a function with other code, if that has an effect. from is
// the file that it was in.
func (l *linker) edit(k *Known, from, source string, f *obj.File, a *obj.Atom) {
	recast := l.isRecast(source, a.Name())
	if recast {
		l.patch.Recast = append(l.patch.Recast, Redirect{At: k.Addr, Name: a.Name(), Source: source})
	}
	if recast && strings.TrimPrefix(a.Name(), "_") == "main" {
		l.reason("the parameters or the result of main changed, and nothing calls it again")
	}
	switch {
	case coroutine(a) != "":
		l.reason("a coroutine changed, and one that waits would go on in the new code: %s", a.Name())
	case isThreadInit(a):
		l.reason("the code that sets up thread-locals changed, and running threads have done that")
	case l.isSpent(f, a):
		l.reason("%s changed, and it only runs at startup", a.Name())
	case recast && !l.Optimised[source]:
		l.patch.recast = append(l.patch.recast, a.Name())
		l.moved[k] = a.Name()
		l.load(f, source, a)
	case l.replaceable(from, k, f, a):
		l.checkOnce(from, f, a)
		if recast {
			l.recast(source, a)
		}
		l.change(k, from, source, f, a)
	}
}

func (l *linker) isRecast(source, name string) bool {
	return !l.carry && slices.ContainsFunc(append(slices.Clone(l.changes), l.keep[source]), func(c Change) bool { return c.Source == source && slices.Contains(c.Recast, name) })
}

// change lets a function of the program jump to its new version.
func (l *linker) change(k *Known, from, source string, f *obj.File, a *obj.Atom) {
	if l.edited[k] || !l.replaceable(from, k, f, a) {
		return
	}
	l.edited[k] = true
	fp := f.Fingerprint(a)
	l.funcs = append(l.funcs, swap{k, l.load(f, source, a), from})
	l.patch.commit = append(l.patch.commit, func() { k.FP = fp })
}

func (l *linker) follow() {
	for ; l.seen < len(l.order); l.seen++ {
		pl := l.order[l.seen]
		in := cmp.Or(pl.by, l)
		in.checkFirstUse(pl)
		if pl.atom.NoUnwind {
			l.reason("hotcraft can't read the unwind information of %s, so an exception couldn't pass it", pl.atom.Name())
		}
		for _, r := range pl.atom.Relocs {
			in.visit(pl, r, false)
		}
		for _, f := range pl.file.Frames[pl.atom] {
			if f.CIE != nil {
				for _, r := range f.CIE.Relocs {
					l.visit(pl, r, true)
				}
			}
			for _, r := range f.FDE.Relocs {
				l.visit(pl, r, true)
			}
		}
	}
}

func (l *linker) refuseLost() {
	if n := len(l.lost); n == 1 {
		l.reason("the variable %s can't be found in the program, and its value would be lost", l.lost[0])
	} else if n > 1 {
		more := ""
		if n > 4 {
			more = fmt.Sprintf(" and %d more", n-3)
			l.lost = l.lost[:3]
		}
		l.reason("%d variables can't be found in the program, and their values would be lost: %s%s", n, strings.Join(l.lost, ", "), more)
	}
}

func (l *linker) layout() error {
	p := l.Program
	l.patch.CodeAddr = align(p.Code, p.Page)
	l.patch.DataAddr = align(p.DataAt, 64)
	most := uint64(1)
	for _, pl := range l.order {
		a := pl.atom
		buf, base, to, with := &l.patch.Data, l.patch.DataAddr, a.Align, byte(0)
		if a.Kind == obj.Text {
			buf, base, to, with = &l.patch.Code, l.patch.CodeAddr, max(to, 16), int3
		} else if isDescriptor(a) {
			to = max(to, 8) // clang leaves that to the linker
		}
		most = max(most, to)
		for (base+uint64(len(*buf)))&(to-1) != 0 {
			*buf = append(*buf, with)
		}
		*buf = append(*buf, a.Lead...)
		pl.addr = base + uint64(len(*buf))
		b := make([]byte, max(a.Size, pl.least))
		copy(b, a.Data)
		*buf = append(*buf, b...)
		if a.Kind == obj.TLS && !isDescriptor(a) {
			l.inBlocks(pl)
		}
	}
	err := l.enough(l.patch.CodeAddr+uint64(len(l.patch.Code)), l.patch.DataAddr+uint64(len(l.patch.Data)))
	var m *full
	if errors.As(err, &m) {
		m.need += most // the new memory may need more of it to align them
	}
	return err
}

func (l *linker) relocate() error {
	for _, pl := range l.order {
		for _, r := range pl.atom.Relocs {
			if err := l.place(pl, r, pl.addr); err != nil {
				return err
			}
		}
	}
	if err := l.unwind(); err != nil {
		return err
	}
	done := map[uint64]bool{}
	for _, c := range l.funcs {
		a, was := c.pl.atom, c.k.FP
		spans := l.spans(c.pl)
		if !done[c.k.Addr] {
			done[c.k.Addr] = true
			if old := l.Objects[c.source]; old != nil && old.Defs[a.Name()] != nil {
				was = Version(was, l.Renewed(c.source, old.Defs[a.Name()].Atom))
			}
			renewed := renewed(a, func(s *obj.Sym) int {
				if k := l.present(c.pl.source, s); l.moved[k] != "" {
					return l.renewals + 1
				} else if k != nil {
					return k.since
				}
				return 0
			})
			l.patch.Redirects = append(l.patch.Redirects, Redirect{At: c.k.Addr, To: l.guard(c.k, c.pl.addr), Size: c.k.Size, Body: c.pl.addr, ToSize: a.Size, Parts: spans[1:],
				Name: a.Name(), Source: c.pl.source, From: c.source, Was: was, Is: Version(c.pl.file.Fingerprint(a), renewed), Old: l.compiled(c.source, a.Name()), Renewed: renewed})
		}
		l.patch.commit = append(l.patch.commit, func() { c.k.jumps, c.k.spans = true, spans })
	}
	if *l.blocks > ThreadLocals {
		return &Restart{Reasons: []string{"there is no room for more thread-locals"}}
	}
	for _, pl := range l.inits {
		l.patch.Inits = append(l.patch.Inits, pl.addr)
	}
	return l.room()
}

func (l *linker) spans(pl *place) []Span {
	out := []Span{{From: pl.addr, To: pl.addr + pl.atom.Size, Name: pl.atom.Name()}}
	for _, r := range pl.atom.Relocs {
		if t := r.Sym.Atom; t != nil && obj.IsPart(t.Name()) && l.placed[t] != nil {
			out = append(out, Span{From: l.placed[t].addr, To: l.placed[t].addr + t.Size, Name: pl.atom.Name()})
		}
	}
	return out
}

func (l *linker) room() error {
	l.patch.Code = padCode(l.patch.Code, 16)
	code, data := l.patch.CodeAddr+uint64(len(l.patch.Code)), l.patch.DataAddr+uint64(len(l.patch.Data))
	if n := uint64(len(l.patch.Redirects)); n > 0 { // for Mark
		code, data = code+(n+1)*MarkSize, data+n+2*markLine
	}
	return l.enough(code, data)
}

// enough reports that a module needs more memory, if new code or data would
// end after what it has.
func (p *Program) enough(code, data uint64) error {
	if code <= p.CodeEnd && data <= p.DataEnd {
		return nil
	}
	return &full{p, max(code-p.Code, data-p.DataAt) + p.Page}
}

func (l *linker) place(pl *place, r obj.Reloc, at uint64) error {
	err := l.apply(pl, r, at, false)
	var far farError
	if errors.As(err, &far) {
		return &Restart{Reasons: []string{fmt.Sprintf("the program hasn't used %s before, and %s can't reach it without a new build", string(far), pl.atom.Name())}}
	} else if err != nil {
		return fmt.Errorf("%s+%#x: %w", pl.atom.Name(), r.Off, err)
	}
	return nil
}

func (l *linker) finish() {
	defer l.record()
	l.rest()
	if len(l.order) == 0 {
		return
	}
	p := l.Program
	l.patch.Loaded = l.loaded()
	l.readImages()
	for _, pl := range l.order {
		l.publish(pl)
	}
	l.patch.spend = func() {
		p.Code, p.DataAt, *p.Blocks = l.patch.CodeAddr+uint64(len(l.patch.Code)), l.patch.DataAddr+uint64(len(l.patch.Data)), *l.blocks
	}
}

func (l *linker) record() {
	l.away()
	if len(l.patch.Inits) == 0 {
		l.patch.commit, l.patch.keeps = append(l.patch.commit, l.patch.keeps...), nil
	}
	l.patch.commit = append(l.patch.commit, func() {
		l.New = false
		l.rename()
		for _, c := range l.changes {
			l.note(&l.past, c)
		}
		for _, c := range l.changes {
			if l.objects[c.Source] == nil {
				delete(l.Objects, c.Source)
				delete(l.plain, c.Source)
			} else {
				l.Objects[c.Source] = c.New
			}
		}
		for src, c := range l.keep {
			if c.New == nil {
				delete(l.Spare, src)
			} else if !c.Stray && !slices.Contains(l.patch.Joined, src) {
				l.Spare = with(l.Spare, src, c.New)
			}
		}
		for _, c := range append(slices.Clone(l.changes), slices.Collect(maps.Values(l.keep))...) {
			if c.matched != nil {
				c.matched()
			}
		}
	})
	l.strand()
}

// publish makes a newly loaded function or variable part of the program, so
// that later patches use the same copy.
func (l *linker) publish(pl *place) {
	a, fp := pl.atom, pl.file.Fingerprint(pl.atom)
	if a.Name() == "" || obj.IsPart(a.Name()) || l.apart[pl.file] != nil || a.Kind == obj.Text && obj.IsStartup(a.Name()) {
		return
	}
	k := l.find(pl.source, a)
	if k != nil && a.Kind != obj.ROData {
		return // a changed function: it keeps its address, which now jumps here
	}
	if a.Kind == obj.Text && !l.resumed(pl.source, a) && !slices.Contains(l.patch.recast, a.Name()) && !slices.ContainsFunc(l.patch.Nested, func(r Redirect) bool { return r.Name == a.Name() }) {
		l.patch.Added = append(l.patch.Added, a.Name())
	}
	kind := a.Kind
	if kind == obj.ROData {
		kind = obj.Data // the memory of patches can be written
	}
	since := 0
	if l.moved[l.was(pl.source, a)] != "" {
		since = l.renewals + 1
	}
	addr := pl.addr
	if a.Kind == obj.TLS && !isDescriptor(a) {
		addr = pl.block | inBlock
	}
	l.patch.keeps = append(l.patch.keeps, func() {
		l.renewals = max(l.renewals, since)
		if a.Kind == obj.Text {
			l.remember(pl)
		}
		for _, n := range a.Names {
			if n.Global && l.moved[l.Globals[n.Name]] != "" {
				if l.anew == nil {
					l.anew = map[string]bool{}
				}
				l.anew[n.Name] = true
			}
			l.table(pl.source, n.Global)[n.Name] = &Known{Addr: addr, Size: max(a.Size, pl.least), FP: fp, Kind: kind, TLS: a.Kind == obj.TLS, Added: !n.Hidden, since: since}
		}
		for _, n := range pl.file.Parts(a) {
			if n.Off > 0 {
				l.table(pl.source, n.Global)[n.Name] = &Known{Addr: pl.addr + n.Off, FP: fp, Kind: kind, since: since}
			}
		}
	})
}

// remember keeps the code of a function that the program's file doesn't have.
func (l *linker) remember(pl *place) {
	if l.written == nil {
		l.written = map[uint64][]byte{}
	}
	code := l.bytes(pl.addr)
	l.written[pl.addr] = bytes.Clone(code[:min(uint64(len(code)), pl.atom.Size+after)])
}

// same reports whether a function or variable that differs from the program's
// copy didn't change in this file. An inline function has a copy in each file
// that uses it. The program has one of them, and compilers may emit slightly
// different code for the others.
func (l *linker) same(source string, a *obj.Atom, fp string) bool {
	old := l.oldFP(source, a.Name())
	if old == fp || !a.Names[0].Global {
		return old == fp
	}
	// The linker takes one that isn't weak. If all are, it's the same function
	// everywhere, so one that is new in this file didn't change if it's in
	// another file that didn't.
	for src, f := range l.objects {
		d := f.Defs[a.Name()]
		if src == source || d == nil || !d.Global || d.Atom == nil {
			continue
		}
		if !d.Weak || a.Names[0].Weak && old == "" && l.oldFP(src, a.Name()) == f.Fingerprint(d.Atom) {
			return true
		}
	}
	return false
}

func (l *linker) oldFP(source, name string) string {
	if f := l.Objects[source]; f != nil {
		if s := f.Defs[name]; s != nil {
			return f.Fingerprint(s.Atom)
		}
	}
	return ""
}

func (l *linker) compiled(source, name string) []byte {
	if f := l.Objects[source]; f != nil {
		if s := f.Defs[name]; s != nil {
			return s.Atom.Data
		}
	}
	return nil
}

func (l *linker) reason(format string, args ...any) {
	s := fmt.Sprintf(format, args...)
	for _, r := range l.reasons {
		if r == s {
			return
		}
	}
	l.reasons = append(l.reasons, s)
}

func (l *linker) load(f *obj.File, source string, a *obj.Atom) *place {
	pl := l.placed[a]
	if pl == nil && a.Section == obj.Tentative {
		if src, b := l.largest(source, a); b != a {
			l.placed[a] = l.load(l.objects[src], src, b)
			return l.placed[a]
		}
	}
	if pl == nil && len(a.Names) > 0 && a.Names[0].Global {
		pl = l.several[a.Name()] // from another file of this save
		l.placed[a] = pl
	}
	if pl == nil {
		l.join(source)
		pl = &place{file: f, source: source, atom: a}
		l.placed[a] = pl
		l.order = append(l.order, pl)
		if len(a.Names) > 0 && a.Names[0].Global {
			l.several[a.Name()] = pl
		}
	}
	return pl
}

func (l *linker) visit(pl *place, r obj.Reloc, unwind bool) {
	if r.Unread {
		l.reason("%s has an instruction that hotcraft doesn't know", pl.atom.Name())
		return
	}
	if r.Kind == obj.Unknown {
		l.reason("%s uses something that hotcraft can't link (relocation type %d)", pl.atom.Name(), r.Type)
		return
	}
	for _, s := range []*obj.Sym{r.Sym, r.Sub} {
		if s == nil {
			continue
		}
		var err error
		if pair(r.Kind) {
			_, _, err = l.thread(pl, s, r)
		} else {
			_, err = l.target(pl, s, r, unwind)
		}
		if err == nil && r.ThreadLocal && l.whole == nil {
			err = l.checkAccess(pl, r)
		}
		var lost lostError
		if errors.As(err, &lost) {
			if !slices.Contains(l.lost, string(lost)) {
				l.lost = append(l.lost, string(lost))
			}
		} else if err != nil {
			l.reason("%v", err)
		}
	}
}

// resolve returns the address a reference from pl to s stands for, without
// the addend. Everything the program has resolves to the program's copy;
// anything else is loaded.
func (l *linker) resolve(pl *place, s *obj.Sym, r obj.Reloc, unwind bool) (uint64, error) {
	if l.whole != nil {
		return l.whole.resolve(pl, s, r, unwind)
	}
	t := s.Atom
	if t == nil {
		return l.extern(s, r.ThreadLocal)
	}
	if s.Picks {
		return 0, picked(s.Name)
	}
	from, f := pl.atom, pl.file
	pl, t = l.origin(pl, t)
	if k := l.table(pl.source, s.Global)[s.Name]; k != nil && s.Thunk() && !unwind && l.moved[l.was(pl.source, t)] == "" {
		return l.at(k, 0)
	}
	k := l.find(pl.source, t)
	switch {
	case labels(t, from):
	case obj.IsPart(t.Name()):
	case t.Kind == obj.Text && l.once[from] && from.Calls(r) && l.placed[t] != nil && !destructor.MatchString(t.Name()):
	case t.Kind == obj.Text:
		off := f.At(from, r, s)
		if off == 0 && !unwind && (k == nil || k.Added) && l.points(from, r, t) {
			if j := l.address(t); j != nil {
				return j.addr() + s.Off, j.err
			}
		}
		// A place inside a function, or its unwind information, means this
		// very copy. The function itself means whichever copy is current:
		// its first address, which jumps there.
		if k != nil && !unwind && (off == 0 || t != from && l.placed[t] == nil) {
			return l.at(k, s.Off)
		}
	case t.Kind == obj.ROData:
		if n := t.Name(); k != nil && (obj.IsVTable(n) || obj.IsTypeInfo(n) || k.FP == pl.file.Fingerprint(t)) {
			return l.at(k, s.Off)
		} else if k == nil {
			at, err := l.settle(pl, t)
			return at + s.Off, err
		}
	case k != nil:
		return l.at(k, s.Off)
	case t.Kind == obj.TLS:
		v, err := l.newThreadLocal(pl.file, pl.source, t)
		return v + s.Off, err
	default:
		if len(t.Names) > 0 && l.moved[l.Program.find(pl.source, t)] == "" {
			if l.joins(t) {
				at, err := l.settle(pl, t)
				return at + s.Off, err
			} else if v, ok, err := l.common(t.Names[0]); ok || err != nil {
				return v + s.Off, err
			}
		}
		if l.absent[pl.source][t.Name()] && !strings.HasPrefix(t.Name(), "DW.ref.") { // the compiler's own, for exceptions
			return 0, lostError(t.Name())
		}
	}
	return l.load(pl.file, pl.source, t).addr + s.Off, nil
}

// settle loads something new, unless the module shares another one's.
func (l *linker) settle(pl *place, t *obj.Atom) (uint64, error) {
	if l.joins(t) && !t.Names[0].Picks {
		return l.joined(pl, t)
	}
	return l.load(pl.file, pl.source, t).addr, nil
}

// lostError names a variable that the program should have. A new copy would
// lack what the program has done with it.
type lostError string

func (e lostError) Error() string { return "no variable " + string(e) + " in the program" }

// farError names a variable of a library that code can't reach.
type farError string

func (e farError) Error() string { return string(e) + " is out of reach" }

func picked(name string) error {
	return fmt.Errorf("%s is one of several functions, picked at startup (ifunc or target_clones)", name)
}

// outdated reports whether the program's constant has another text than the file that defines
// it: while it was static there, the global one wasn't kept up to date.
func (l *linker) outdated(name string, k *Known) bool {
	if k.Kind != obj.ROData && !k.Added || k.FP == "" {
		return false
	}
	f, _, d := l.defined(name)
	return d != nil && d.Atom.Kind == obj.ROData && !obj.IsVTable(name) && !obj.IsTypeInfo(name) && !d.Weak && k.FP != f.Fingerprint(d.Atom)
}

func (l *linker) extern(s *obj.Sym, threadLocal bool) (uint64, error) {
	if err := l.wrapped(s.Name); err != nil {
		return 0, err
	}
	if k := l.given[""][s.Name]; k != nil {
		return l.at(k, 0)
	}
	if k := l.Globals[s.Name]; k != nil && l.moved[k] == "" && !l.outlived[s.Name] && !l.outdated(s.Name, k) {
		if k.Picks {
			return 0, picked(s.Name)
		}
		if src := l.loose[s.Name]; src != "" {
			l.join(src)
		}
		return l.at(k, 0)
	}
	if l.Windows {
		if at, ok, err := l.imported(s.Name); ok {
			return at, err
		}
	}
	switch strings.TrimLeft(s.Name, "_") {
	case "dso_handle":
		return l.dsoHandle()
	case "tlv_bootstrap": // in the descriptor of a new thread-local
		return l.agent()
	}
	in := l.source(s.Name, threadLocal)
	if in.err != nil {
		return 0, in.err
	}
	if src := in.file; src != "" {
		f := l.file(src)
		d := f.Defs[s.Name]
		if d.Picks {
			return 0, picked(s.Name)
		}
		if k := l.find(src, d.Atom); k != nil && k.FP != dropped && (d.Atom.Kind != obj.ROData || k.FP == f.Fingerprint(d.Atom)) {
			return l.at(k, d.Off) // under another name
		}
		if d.Atom.Kind == obj.TLS {
			v, err := l.newThreadLocal(f, src, d.Atom)
			return v + d.Off, err
		}
		if (d.Atom.Kind == obj.Data || d.Atom.Kind == obj.BSS) && l.absent[src][d.Atom.Name()] {
			return 0, lostError(d.Atom.Name())
		}
		at, err := l.settle(&place{file: f, source: src}, d.Atom)
		return at + d.Off, err
	}
	if in.addr != 0 {
		return in.addr, nil
	}
	if v, ok, err := l.beyond(s.Name, false); ok || err != nil {
		return v, err
	}
	if !s.Weak {
		return 0, l.nowhere(s.Name)
	}
	return 0, nil
}

func (l *linker) lookup(name string) (uint64, error) {
	v, ok := l.externs[name]
	if ok {
		return v, nil
	}
	v, err := l.Lookup(name)
	if err == nil {
		l.externs[name] = v
	}
	return v, err
}

// dsoHandle returns the address that says which program or library an object
// belongs to that is destroyed at exit. macOS's linker makes it up: it is the
// start of the program. On Linux a startup file has it.
func (l *linker) dsoHandle() (uint64, error) {
	if at := l.DSOHandle(); at != 0 {
		return at, nil
	}
	return 0, errors.New("the program has no __dso_handle")
}

// DSOHandle is that address, or 0.
func (p *Program) DSOHandle() uint64 {
	for _, n := range []string{"__dso_handle", "__mh_execute_header"} {
		if k := p.Globals[n]; k != nil {
			return k.Addr
		}
	}
	return p.Header
}

func (l *linker) apply(pl *place, r obj.Reloc, base uint64, unwind bool) error {
	at := base + r.Off
	if pair(r.Kind) {
		return l.applyPair(pl, r, at)
	}
	s, err := cmp.Or(pl.by, l).target(pl, r.Sym, r, unwind)
	if l.finds[at] {
		s, err = l.agent()
	}
	if err != nil {
		return err
	}
	if l.Windows {
		if s, err = l.fromWindows(pl, r, s); err != nil {
			return err
		}
	}
	v := s + uint64(r.Add)
	if offset, ok := blockOffset(s); ok { // in a descriptor
		v = offset + uint64(r.Add)
	}
	switch r.Kind {
	case obj.Diff32, obj.Diff64:
		sub, err := l.resolve(pl, r.Sub, obj.Reloc{}, unwind)
		if err != nil {
			return err
		}
		if r.Kind == obj.Diff64 {
			le.PutUint64(l.bytes(at), v-sub)
			return nil
		}
		return l.put32(at, int64(v-sub))
	case obj.Abs64:
		le.PutUint64(l.bytes(at), v)
		return nil
	case obj.PCRel64:
		le.PutUint64(l.bytes(at), v-at)
		return nil
	case obj.PCRel32, obj.Offset32:
		if l.put32(at, int64(v-at)) == nil {
			return nil
		}
		if pl.atom.Kind == obj.Text && !unwind && r.Off >= 3 && l.lea(at-3) {
			l.bytes(at - 2)[0] = 0x8b // load it from a slot instead
			return l.put32(at, int64(l.slot(v+4)-4-at))
		}
		return farError(r.Sym.Name)
	case obj.Abs32:
		if v != uint64(uint32(v)) {
			return farError(r.Sym.Name)
		}
		return l.put32(at, int64(int32(v)))
	case obj.Abs32S:
		if l.put32(at, int64(v)) != nil {
			return farError(r.Sym.Name)
		}
		return nil
	case obj.TPOff32:
		return l.put32(at, int64(v))
	case obj.ImageRel32:
		return l.fromStart(pl, r, at, v)
	case obj.Call32:
		if d := int64(v - at); d != int64(int32(d)) {
			v = l.stub(pl.source, s) + uint64(r.Add)
		}
		return l.put32(at, int64(v-at))
	case obj.GOTPCRel32, obj.TPOffGOT32:
		return l.put32(at, int64(l.slot(s)+uint64(r.Add)-at))
	case obj.GOTOff64, obj.GOTSlot64:
		got, err := l.extern(&obj.Sym{Name: "_GLOBAL_OFFSET_TABLE_"}, false)
		if err != nil {
			return err
		}
		if r.Kind == obj.GOTSlot64 {
			v = l.slot(s) + uint64(r.Add)
		}
		le.PutUint64(l.bytes(at), v-got)
		return nil
	case obj.Call26:
		if d := int64(v - at); d < -(1<<27) || d >= 1<<27 {
			v = l.stub(pl.source, v)
		}
		return l.insn(at, 0x03ffffff, uint32(int64(v-at)>>2))
	case obj.GOTPage21, obj.TPPage21, obj.Page21:
		if r.Kind != obj.Page21 {
			v = l.slot(v)
		}
		return l.pageOrOffset(r, at, v)
	case obj.GOTPageOff12, obj.TPPageOff12, obj.PageOff12:
		if r.Kind != obj.PageOff12 {
			v = l.slot(v)
		}
		return l.pageOrOffset(r, at, v)
	case obj.TPHigh12, obj.TPOff12:
		if v >= 1<<24 {
			return farError(r.Sym.Name)
		}
		if r.Kind == obj.TPHigh12 {
			v >>= 12
		}
		return l.pageOrOffset(r, at, v)
	}
	return fmt.Errorf("unsupported relocation %d", r.Kind)
}

// pageOrOffset has an arm64 instruction reach v: an ADRP its page, another one its place
// there.
func (l *linker) pageOrOffset(r obj.Reloc, at, v uint64) error {
	in, sh := le.Uint32(l.bytes(at)), uint32(0)
	if in&0x9f000000 == 0x90000000 {
		d := int64(v&^0xfff-at&^0xfff) >> 12
		if d < -(1<<20) || d >= 1<<20 {
			return farError(r.Sym.Name)
		}
		return l.insn(at, 3<<29|0x7ffff<<5, uint32(d&3)<<29|uint32(d>>2&0x7ffff)<<5)
	}
	if in&0x3b000000 == 0x39000000 { // a load or store scales its offset
		if sh = in >> 30; sh == 0 && in&0x04800000 == 0x04800000 {
			sh = 4
		}
	}
	off := uint32(v & 0xfff)
	if off&(1<<sh-1) != 0 {
		return fmt.Errorf("%s is misaligned", r.Sym.Name)
	}
	return l.insn(at, 0xfff<<10, off>>sh<<10)
}

// bytes returns the patch's bytes that will be at addr.
func (l *linker) bytes(addr uint64) []byte {
	if d := addr - l.patch.CodeAddr; addr >= l.patch.CodeAddr && d < uint64(len(l.patch.Code)) {
		return l.patch.Code[d:]
	}
	if i := sort.Search(len(l.patch.Writes), func(i int) bool { return l.patch.Writes[i].Addr > addr }) - 1; i >= 0 && addr-l.patch.Writes[i].Addr < uint64(len(l.patch.Writes[i].Data)) {
		return l.patch.Writes[i].Data[addr-l.patch.Writes[i].Addr:]
	}
	return l.patch.Data[addr-l.patch.DataAddr:]
}

func (l *linker) put32(at uint64, v int64) error {
	if v != int64(int32(v)) {
		return fmt.Errorf("target out of reach")
	}
	le.PutUint32(l.bytes(at), uint32(v))
	return nil
}

// lea reports whether an instruction computes an address from its own.
func (l *linker) lea(at uint64) bool {
	b := l.bytes(at)
	return l.JumpSize == 5 && b[0]&0xfb == 0x48 && b[1] == 0x8d && b[2]&0xc7 == 0x05
}

func (l *linker) insn(at uint64, mask, bits uint32) error {
	b := l.bytes(at)
	le.PutUint32(b, le.Uint32(b)&^mask|bits&mask)
	return nil
}

// slot returns the address of a pointer to v.
func (l *linker) slot(v uint64) uint64 {
	if a, ok := l.slots[v]; ok {
		return a
	}
	l.patch.Data = pad(l.patch.Data, 8)
	a := l.patch.DataAddr + uint64(len(l.patch.Data))
	l.patch.Data = le.AppendUint64(l.patch.Data, v)
	l.slots[v] = a
	return a
}

// stub returns the address of code that jumps to v, however far it is.
func (l *linker) stub(source string, v uint64) uint64 {
	a, ok := l.stubs[v]
	if !ok {
		l.patch.Code = padCode(l.patch.Code, 16)
		a = l.patch.CodeAddr + uint64(len(l.patch.Code))
		if l.JumpSize == 4 { // arm64: ldr x16, [pc, #8]; br x16; address
			l.patch.Code = append(l.patch.Code, 0x50, 0, 0, 0x58, 0, 2, 0x1f, 0xd6)
		} else { // x86-64: jmp [rip+2]; padding; address
			l.patch.Code = append(l.patch.Code, 0xff, 0x25, 2, 0, 0, 0, 0xcc, 0xcc)
		}
		l.patch.Code = le.AppendUint64(l.patch.Code, v)
		l.stubs[v] = a
	}
	if !slices.Contains(l.uses[source], a) {
		l.uses[source] = append(l.uses[source], a)
	}
	return a
}

// unwind writes the unwind records of the loaded functions.
func (l *linker) unwind() error {
	if l.Windows {
		return l.unwindWindows()
	}
	type rec struct {
		pl *place
		r  *obj.Record
		at uint64
	}
	var recs []rec
	cies := map[*obj.Record]uint64{}
	l.patch.Data = pad(l.patch.Data, 8)
	start := l.patch.DataAddr + uint64(len(l.patch.Data))
	add := func(pl *place, r *obj.Record) uint64 {
		at := l.patch.DataAddr + uint64(len(l.patch.Data))
		l.patch.Data = append(l.patch.Data, r.Data...)
		recs = append(recs, rec{pl, r, at})
		return at
	}
	for _, pl := range l.order {
		for _, f := range pl.file.Frames[pl.atom] {
			cie, ok := cies[f.CIE]
			if !ok {
				cie = add(pl, f.CIE)
				cies[f.CIE] = cie
			}
			at := add(pl, f.FDE)
			l.patch.Frames = append(l.patch.Frames, Frame{pl.addr, pl.addr + pl.atom.Size, at})
			le.PutUint32(l.bytes(at+4), uint32(at+4-cie))
		}
	}
	if len(recs) == 0 {
		return nil
	}
	l.patch.Data = append(l.patch.Data, 0, 0, 0, 0)
	l.patch.Unwind = start
	l.patch.UnwindLen = l.patch.DataAddr + uint64(len(l.patch.Data)) - start
	for _, r := range recs {
		for _, rel := range r.r.Relocs {
			if err := l.apply(r.pl, rel, r.at, true); err != nil {
				return fmt.Errorf("unwind information of %s: %w", r.pl.atom.Name(), err)
			}
		}
	}
	return nil
}

func align(v, a uint64) uint64 { return (v + a - 1) &^ (a - 1) }

func pad(b []byte, a uint64) []byte { return fill(b, a, 0) }

const int3 = 0xcc // of x86-64

// padCode fills up with what a jump can go over.
func padCode(b []byte, a uint64) []byte { return fill(b, a, int3) }

func fill(b []byte, a uint64, with byte) []byte {
	for uint64(len(b))&(a-1) != 0 {
		b = append(b, with)
	}
	return b
}

// Names returns the redirected functions' names, sorted.
func (p *Patch) Names() []string {
	out := slices.Clone(p.recast)
	for _, r := range slices.Concat(p.Nested, p.Redirects, p.Originals) {
		out = append(out, r.Name)
	}
	sort.Strings(out)
	return out
}
