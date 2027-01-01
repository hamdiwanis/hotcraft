package link

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/decl"
	"github.com/hamdiwanis/hotcraft/internal/entry"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/x86"
)

// An optimising compiler copies functions into their callers and fits the rest
// to each other: a caller may know which registers a function leaves alone, or
// that it never returns. A save is safe if every function of the file whose
// code differs is replaced, all at once: then the program has the same code as
// a new build. What is left is old code that still runs, and what the compiler
// did to variables.

// retired is code of a function that was replaced. A thread may still be in it.
type retired struct {
	source string
	name   string
	calls  map[string]bool // functions of its file, also through others
	spans  []Span
	gone   bool // the new code doesn't have the function, but it may still be called
	plain  bool // its file runs without optimisation since
	begun  bool // it is a coroutine's, and one that waits goes on in it

	uses     map[string]bool // what its own code refers to
	pointer  bool            // it also calls what a pointer leads to
	promised map[string]bool // functions that were declared in another way when it was compiled
	declared *decl.View      // what it was compiled with
	simple   bool            // it isn't optimised, so it only relies on what decl.Broken says, and on ways
	ways     map[string]obj.Way

	unaligned map[string]bool // functions that it calls without aligning the stack, also through others
}

// waits reports whether old code may rely on something that has changed.
func (o retired) waits() bool {
	return !o.simple || o.pointer && len(o.promised) > 0 || slices.ContainsFunc(slices.Collect(maps.Keys(o.uses)), o.relies)
}

// Span is a piece of code in the program. The first instruction of the program's
// own functions isn't in it: there the jump will be.
type Span struct {
	From, To uint64
	Name     string // of its function
	Result   string // the function whose old result it may go on with, or ""
}

// swap is a function that a save replaces.
type swap struct {
	k      *Known
	pl     *place
	source string
}

const after = 5 + 15 // how much of what comes after a function counts: a jump, and an instruction

// Entry says why a jump can't be written at the start of a function, or "".
func (p *Program) Entry(source string, k *Known, name string) string {
	if p.JumpSize == 4 || k.jumps || k.Size == 0 {
		return ""
	}
	if p.Read == nil {
		if k.Size < p.JumpSize {
			return tooSmall(name)
		}
		return ""
	}
	jump := entry.Place(p.Bytes(k.Addr, k.Size))
	return p.under(source, k, name, jump, jump+int(p.JumpSize))
}

// Free reports whether a jump can take a function's code from one offset to another.
func (p *Program) Free(source, name string, at uint64, from, to int) bool {
	k := cmp.Or(p.Locals[source][name], p.Globals[name])
	return k != nil && k.Addr == at && p.Read != nil && p.under(source, k, name, from, to) == ""
}

func (p *Program) under(source string, k *Known, name string, from, to int) string {
	code := p.Bytes(k.Addr, k.Size+after)
	size, jump, end := int64(min(k.Size, uint64(len(code)))), int64(from), int64(to)
	inside := func(at int64) bool { return at > jump && at < end }
	for at := int64(0); at < size; {
		in, ok := x86.Decode(code[at:])
		if !ok {
			return fmt.Sprintf("the program's code of %s can't be read", name)
		}
		at += int64(in.Len)
		switch in.Kind {
		case x86.Jump, x86.JumpIf:
			if inside(at + in.Rel) {
				return fmt.Sprintf("%s has a loop at its very start, and a call that is still in it would crash", name)
			}
		case x86.Call, x86.CallAny:
			if inside(at) {
				return fmt.Sprintf("%s starts with a call, so it can't be redirected", name)
			}
		}
	}
	for at := size; at < end; {
		in, ok := x86.Decode(code[at:])
		if !ok || in.Kind != x86.Nop && code[at] != 0xcc {
			return tooSmall(name)
		}
		at += int64(in.Len)
	}
	// Its parts and its jump tables may lead back there too.
	for _, part := range p.parts(source, name) {
		code := p.Bytes(part.Addr, part.Size)
		for at := int64(0); at < int64(len(code)); {
			in, ok := x86.Decode(code[at:])
			if !ok {
				return fmt.Sprintf("the program's code of %s can't be read", name)
			}
			at += int64(in.Len)
			if (in.Kind == x86.Jump || in.Kind == x86.JumpIf) && inside(int64(part.Addr-k.Addr)+at+in.Rel) {
				return fmt.Sprintf("%s has a loop at its very start, and a call that is still in it would crash", name)
			}
		}
	}
	if f := p.Objects[source]; f != nil {
		if s := f.Defs[name]; s != nil && s.Atom != nil && slices.ContainsFunc(f.Cases(s.Atom), inside) {
			return fmt.Sprintf("%s has a loop at its very start, and a call that is still in it would crash", name)
		}
	}
	return ""
}

func tooSmall(name string) string { return name + " is too small to redirect" }

// Bytes returns the code of a function: the program's own, or what a patch
// loaded.
func (p *Program) Bytes(addr, n uint64) []byte {
	if code, ok := p.written[addr]; ok {
		return code[:min(n, uint64(len(code)))]
	}
	return p.Read(addr, n)
}

// parts returns the program's copies of what the compiler moved out of a
// function.
func (p *Program) parts(source, name string) []*Known {
	var out []*Known
	in := func(t map[string]*Known) {
		for n, k := range t {
			if strings.HasPrefix(n, name) && obj.IsPart(n) && strings.TrimRight(n, ".0123456789") == name+".cold" {
				out = append(out, k)
			}
		}
	}
	if in(p.Locals[source]); len(out) == 0 {
		for _, t := range p.Locals {
			in(t)
		}
	}
	return out
}

// Parts returns where these copies are.
func (p *Program) Parts(source, name string) []Span {
	var out []Span
	for _, k := range p.parts(source, name) {
		out = append(out, Span{From: k.Addr, To: k.Addr + k.Size, Name: name})
	}
	return out
}

// check adds the reasons why these functions can't be replaced, and the old
// code that must not be running meanwhile.
func (l *linker) check(changes []Change, funcs []swap) {
	replaced := map[*Known]bool{}
	for _, c := range funcs {
		replaced[c.k] = true
		l.shared(c)
	}
	for _, c := range changes {
		old := l.Objects[c.Source]
		if old == nil || !slices.ContainsFunc(funcs, func(f swap) bool { return f.source == c.Source }) {
			continue
		}
		l.writable(c.Source, old, c.New)
		if !l.Optimised[c.Source] {
			continue
		}
		if why := l.Foreign[c.Source]; why != "" {
			l.reason("%s", why)
			continue
		}
		l.variables(old, c.New)
		l.pointers(c.Source, old, c.New, funcs)
	}
	var olds []retired
	for _, c := range funcs {
		n := c.pl.atom.Name()
		if !l.Fitted(c.source, n) {
			continue
		}
		if strings.TrimLeft(n, "_") == "main" && l.Optimised[c.source] {
			l.reason("the change is also in main(), which is running and would go on with its old code")
		}
		if of, hidden := obj.Coroutine(n); hidden && l.objects[c.source].Defs[of+".resume"] != nil {
			l.reason("%s is a coroutine, and its optimised code doesn't show what a suspended one keeps", obj.Begins(of))
		}
		o := l.retire(c)
		olds = append(olds, o)
		if l.again(c) {
			l.patch.Avoid = append(l.patch.Avoid, o.spans...)
		}
	}
	for _, c := range changes {
		if l.Optimised[c.Source] {
			olds = append(olds, l.goOn(c.Source)...)
		}
		if old := l.Objects[c.Source]; old != nil {
			olds = append(olds, l.gone(c, old)...)
		}
	}
	l.retired = olds
	for _, o := range slices.Concat(l.old, olds) {
		// The compiler may have relied on what the functions it calls did.
		from := o.calls
		if of, _ := obj.Coroutine(o.name); o.begun { // it still has its own ones
			from = maps.Clone(from)
			maps.DeleteFunc(from, func(n string, _ bool) bool { to, _ := obj.Coroutine(n); return to == of })
		}
		for n := range calls(l.Objects[o.source], from) {
			if k := l.known(o.source, n); k != nil && replaced[k] {
				l.vacate(o, n)
				break
			}
		}
	}
}

// again reports whether old code that runs would get to the jump.
func (l *linker) again(c swap) bool {
	f := l.Objects[c.source]
	if f == nil || c.k.jumps {
		return false
	}
	again := true
	if !l.cameFrom(c.source, c.pl.atom.Name(), c.k, func(f *obj.File, a *obj.Atom, _ []obj.Shift) { again = f.Again(a) }) && l.Read != nil {
		again = f.Restarts(l.Bytes(c.k.Addr, c.k.Size)) // it can be another file's copy of an inline function
	}
	return again
}

// Old lists the replaced code that a thread may still be in.
func (p *Program) Old() []Span {
	var out []Span
	for _, o := range p.old {
		if o.waits() {
			out = append(out, o.spans...)
		}
	}
	return out
}

// Done forgets the unoptimised code that a patch had put there: no call is left
// in it.
func (p *Program) Done(at uint64) {
	p.old = slices.DeleteFunc(slices.Clone(p.old), func(o retired) bool { return o.simple && len(o.spans) > 0 && o.spans[0].From == at })
}

// Left forgets the replaced code, since no thread is in it any more except for
// what busy lists. Only a thread that is in it already could get there: the
// jumps lead elsewhere. But optimised code of a file that was deoptimised also
// calls functions without a jump.
func (p *Program) Left(busy []Span) {
	is := func(o retired) bool {
		return slices.ContainsFunc(o.spans, func(s Span) bool { return slices.Contains(busy, s) })
	}
	files := map[string]bool{}
	for _, o := range p.old {
		files[o.source] = files[o.source] || is(o)
	}
	p.old = slices.DeleteFunc(slices.Clone(p.old), func(o retired) bool {
		return o.waits() && !o.gone && !is(o) && !(o.plain && files[o.source])
	})
}

// retire describes the copy of a function that the program uses now.
func (l *linker) retire(c swap) retired {
	name := c.pl.atom.Name()
	o := retired{source: c.source, name: name, spans: c.k.spans}
	if f := l.Objects[c.source]; f != nil && f.Defs[name] != nil && f.Defs[name].Atom != nil {
		a := f.Defs[name].Atom
		o.calls = calledBy(f, a)
		o.uses, o.pointer = references(f, a)
		o.declared = f.Declared
	}
	if !c.k.jumps {
		o.spans = append([]Span{{From: c.k.Addr + 1, To: c.k.Addr + c.k.Size, Name: name}}, l.Parts(c.source, name)...)
	}
	return o
}

// gone describes the functions that a file doesn't have any more, and that the
// program can still call: other files can, or it may have a pointer to them.
func (l *linker) gone(c Change, old *obj.File) []retired {
	var out []retired
	for _, a := range old.Atoms {
		if a.Kind != obj.Text || a.Name() == "" || obj.IsPart(a.Name()) || obj.IsStartup(a.Name()) {
			continue
		}
		n := a.Names[0]
		if s := c.New.Defs[n.Name]; s != nil && s.Atom != nil || !n.Global && !l.taken[c.Source][n.Name] || l.known(c.Source, n.Name) == nil {
			continue
		}
		if !l.Fitted(c.Source, n.Name) {
			continue
		}
		o := retired{source: c.Source, name: n.Name, calls: calledBy(old, a), gone: true}
		o.uses, o.pointer = references(old, a)
		o.declared = old.Declared
		out = append(out, o)
	}
	return out
}

// Fitted reports whether the compiler may have fitted a function to those that
// it calls.
func (p *Program) Fitted(source, name string) bool {
	if p.Optimised[source] || p.Objects[source] == nil {
		return p.Optimised[source]
	}
	s := p.Objects[source].Defs[name]
	return s != nil && s.Atom != nil && (s.Atom.Fitted || slices.ContainsFunc(obj.Calls(s.Atom), func(t *obj.Atom) bool { return t.Fitted && strings.Contains(t.Name(), ".") }))
}

func (p *Program) known(source, name string) *Known {
	if k := p.Locals[source][name]; k != nil {
		return k
	}
	return p.Globals[name]
}

func calledBy(f *obj.File, a *obj.Atom) map[string]bool {
	first := map[string]bool{}
	for _, t := range obj.Calls(a) {
		first[t.Name()] = true
	}
	return calls(f, first)
}

// calls adds the functions of a file that some of its functions call, directly
// or through others.
func calls(f *obj.File, from map[string]bool) map[string]bool {
	out := maps.Clone(from)
	todo := slices.Collect(maps.Keys(from))
	for len(todo) > 0 && f != nil {
		s := f.Defs[todo[0]]
		todo = todo[1:]
		if s == nil || s.Atom == nil {
			continue
		}
		for _, t := range obj.Calls(s.Atom) {
			for _, n := range t.Names {
				if !out[n.Name] {
					out[n.Name] = true
					todo = append(todo, n.Name)
				}
			}
		}
	}
	return out
}

// variables refuses a save that would use a variable of the program in another
// way, or lose its value.
func (l *linker) variables(old, new *obj.File) {
	all := map[string]string{}
	maps.Copy(all, old.Vars)
	maps.Copy(all, new.Vars)
	for _, n := range slices.Sorted(maps.Keys(all)) {
		before, had := old.Lookup(n)
		now, has := new.Lookup(n)
		was, is := old.Vars[before], new.Vars[now]
		if !had || !has || was == is || !obj.Stored(was) && !obj.Stored(is) || was == obj.Constant || old.Const[before] && new.Const[now] {
			continue
		}
		name := n[strings.LastIndex(n, ":")+1:]
		if !obj.Stored(was) {
			l.reason("the optimised program has no copy of the variable %s, so its value is lost", name)
		} else {
			l.reason("the compiler now stores the variable %s in another way, so its value would be lost", name)
		}
	}
}

// renumbered refuses changes that give a lambda another number. The program may
// hold closures of the old ones, and those find their code by a symbol with the
// number in it. The body itself is often only inside of other functions.
func (l *linker) renumbered(source string, old, new *obj.File) {
	groups := func(f *obj.File) map[string]map[string]*obj.Atom { // symbol without numbers, numbers
		out := map[string]map[string]*obj.Atom{}
		for _, a := range f.Atoms {
			if a.Kind != obj.Text || !closure.MatchString(a.Name()) || obj.IsPart(a.Name()) {
				continue
			}
			kind := number.ReplaceAllString(a.Name(), "#")
			if out[kind] == nil {
				out[kind] = map[string]*obj.Atom{}
			}
			out[kind][strings.Join(number.FindAllString(a.Name(), -1), " ")] = a
		}
		return out
	}
	refuse := func(kind string) {
		fn, _, _ := strings.Cut(kind, "#")
		fn = fn[strings.LastIndex(fn, "Z")+1:]
		if i := lambdaIn.FindAllStringIndex(fn, -1); i != nil {
			fn = fn[:i[len(i)-1][0]]
		}
		l.reason("a lambda was added, removed or moved in _Z%s", strings.TrimSuffix(strings.TrimSuffix(fn, "NK"), "E"))
	}
	was, is := groups(old), groups(new)
	changed, in := map[string][]string{}, map[string]string{} // by scope: lambdas, and a symbol
	note := func(f *obj.File, name, kind string) {
		for id, scope := range f.About(name) {
			if !slices.Contains(changed[scope], id) {
				changed[scope] = append(changed[scope], id)
			}
			in[scope] = cmp.Or(in[scope], kind)
		}
	}
	for _, kind := range slices.Sorted(maps.Keys(is)) {
		if len(was[kind]) == 0 {
			for _, a := range is[kind] {
				if k := l.Locals[source][a.Name()]; k != nil && k.FP != new.Fingerprint(a) {
					refuse(kind) // an earlier save removed the one with this number
					break
				}
			}
			continue
		}
		same := len(is[kind]) == len(was[kind])
		for id, o := range was[kind] {
			n := is[kind][id]
			if same = same && n != nil; !same {
				break
			}
			if new.Fingerprint(n) == old.Fingerprint(o) {
				continue
			}
			note(old, o.Name(), kind)
			for other, p := range was[kind] {
				if other != id && old.Fingerprint(p) == new.Fingerprint(n) {
					same = false // they changed places
				}
			}
		}
		if !same {
			refuse(kind)
		}
	}
	for _, a := range new.Atoms { // the values of static variables could change places too
		if a.Kind != obj.Text && a.Kind != obj.ROData && closure.MatchString(a.Name()) && old.Defs[a.Name()] != nil {
			note(new, a.Name(), number.ReplaceAllString(a.Name(), "#"))
		}
	}
	before, now := old.LambdasByID(), new.LambdasByID()
	for _, scope := range slices.Sorted(maps.Keys(changed)) {
		if !stayed(before, now, changed[scope]) {
			refuse(in[scope])
		}
	}
	for _, n := range slices.Sorted(maps.Keys(old.Lambdas)) {
		if is, ok := new.Lambdas[n]; ok && is.Captures != old.Lambdas[n].Captures {
			l.reason("the captures of a lambda changed: %s", n)
		}
	}
}

// Symbols have _ZZ4mainENKUliE0_clEi for the second lambda in main, or with
// clang 3$_1 for the second in the file.
var (
	closure = regexp.MustCompile(`EN?K?Ul.*E\d*_|\d\$_\d`)
	number  = regexp.MustCompile(`E\d*_|\d+\$_\d+`)

	lambdaIn = regexp.MustCompile(`EN?K?Ul`)
)

// pointers refuses to replace a local function that the program may have a
// pointer to, if the new code has none. The compiler may then have changed how
// it is called, or left it out.
func (l *linker) pointers(source string, old, new *obj.File, funcs []swap) {
	taken := l.taken[source]
	now := new.Pointed()
	for _, c := range funcs {
		if n := c.pl.atom.Names[0]; c.source == source && !n.Global && taken[n.Name] && !now[n.Name] {
			l.reason("the program may still have a pointer to %s, but the new code calls it in another way", n.Name)
		}
	}
	for n := range taken {
		if s := new.Defs[n]; s != nil && s.Atom != nil {
			continue
		}
		if s := old.Defs[n]; s == nil || s.Global {
			continue
		}
		for fn := range new.Funcs {
			if fn == n || strings.Contains(n, strconv.Itoa(len(fn))+fn) {
				l.reason("the program may still have a pointer to %s, but the new code has it only as a part of others", n)
				break
			}
		}
	}
	l.patch.commit = append(l.patch.commit, func() { l.point(source, now) })
}

func (p *Program) point(source string, names map[string]bool) {
	if p.taken == nil {
		p.taken = map[string]map[string]bool{}
	}
	if p.taken[source] == nil {
		p.taken[source] = map[string]bool{}
	}
	maps.Copy(p.taken[source], names)
}

// shared refuses to redirect code that several functions use, if one of the
// others didn't change in the same way. Compilers and linkers merge functions
// with equal code.
func (l *linker) shared(c swap) {
	a := c.pl.atom
	for _, n := range c.k.Also {
		plain, _, _ := strings.Cut(n, ".") // f.localalias is gcc's
		if slices.ContainsFunc(a.Names, func(s *obj.Sym) bool { return s.Name == n || s.Name == plain }) {
			continue
		}
		found, other := false, false
		for src, f := range l.objects {
			if s := f.Defs[n]; s != nil && s.Atom != nil && s.Atom.Kind == obj.Text {
				if k := l.find(src, s.Atom); k != nil && k.Addr == c.k.Addr {
					found, other = true, other || f.Fingerprint(s.Atom) != c.pl.file.Fingerprint(a)
				}
			}
		}
		if !found || other {
			l.reason("%s and %s have the same code in the program, and only one of them changed", a.Name(), n)
		}
	}
}

// recast refuses new parameters or a new result of an optimised function that old
// code of other files may call, or that something may point to.
func (l *linker) recast(source string, a *obj.Atom) {
	name := a.Name()
	if l.taken[source][name] {
		l.reason("the parameters or the result of %s changed, and the program may have a pointer to it", name)
	}
	if !a.Names[0].Global {
		return
	}
	for _, p := range append([]*linker{l}, l.peers...) {
		for _, src := range slices.Sorted(maps.Keys(p.Objects)) {
			if (p != l || src != source) && slices.ContainsFunc(p.Objects[src].Atoms, func(b *obj.Atom) bool {
				return slices.ContainsFunc(b.Relocs, func(r obj.Reloc) bool { return r.Sym != nil && r.Sym.Global && r.Sym.Name == name })
			}) {
				l.reason("the parameters or the result of %s changed, and %s uses it", name, filepath.Base(src))
			}
		}
	}
}

// writable refuses a variable that moved between writable memory and constants.
func (l *linker) writable(source string, old, new *obj.File) {
	for n, s := range new.Defs {
		if s.Atom == nil || s.Off != 0 || obj.IsVTable(n) || obj.IsTypeInfo(n) {
			continue
		}
		was := old.Defs[n]
		if was == nil || was.Atom == nil {
			continue
		}
		data := func(k obj.Kind) bool { return k == obj.Data || k == obj.BSS }
		if k := l.find(source, s.Atom); k != nil && k.FP != "" && data(k.Kind) == data(s.Atom.Kind) && !l.Optimised[source] {
			continue // the program had a variable all along
		}
		switch {
		case was.Atom.Kind == obj.ROData && data(s.Atom.Kind):
			l.reason("the variable %s is a constant in the program, and the new code changes it", n)
		case data(was.Atom.Kind) && s.Atom.Kind == obj.ROData && l.Optimised[source]:
			l.reason("the variable %s is a constant in the new code, so its value would be lost", n)
		}
	}
}
