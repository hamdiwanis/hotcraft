package link

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// checkOdd refuses changes that a jump from the old functions to the new ones
// can't make.
func (l *linker) checkOdd(source string, old, new *obj.File) {
	l.checkSections(old, new)
	l.checkAliases(old, new)
	l.checkStatics(source, old, new)
	l.checkLiterals(source, old, new)
	l.checkNew(source, old, new)
	l.checkGone(source, old, new)
}

// checkSections refuses changes in an ELF section with several functions or
// variables. Their places in it are those of the program.
func (l *linker) checkSections(old, new *obj.File) {
	places := func(p []*obj.Sym) (out []string) {
		for _, s := range p {
			out = append(out, fmt.Sprint(s.Name, " ", s.Off))
		}
		return out
	}
	for _, n := range slices.Sorted(maps.Keys(new.Defs)) {
		o, d := old.Defs[n], new.Defs[n]
		if o == nil || o.Atom == nil || d.Atom == nil {
			continue
		}
		was, is := old.Parts(o.Atom), new.Parts(d.Atom)
		switch {
		case was == nil && is == nil:
		case d.Atom.Kind == obj.Text:
			if !sameThunks(old, o.Atom, new, d.Atom) && old.Fingerprint(o.Atom) != new.Fingerprint(d.Atom) {
				l.reason("the section %s has several functions, and one of them changed", d.Atom.Section)
			}
		case o.Atom.Size != d.Atom.Size || !slices.Equal(places(was), places(is)):
			l.reason("the section %s has several variables, and they changed", d.Atom.Section)
		}
	}
}

// sameThunks reports whether the program's thunks behind a function go on to do
// for the new one what they should.
func sameThunks(old *obj.File, o *obj.Atom, new *obj.File, n *obj.Atom) bool {
	was, ok := old.Thunks(o)
	is, ok2 := new.Thunks(n)
	return ok && ok2 && maps.Equal(was, is)
}

// checkAliases refuses to let two names of one function or variable go apart,
// or two others together: the program calls them at one address.
func (l *linker) checkAliases(old, new *obj.File) {
	type place struct {
		atom *obj.Atom
		off  uint64
	}
	first := func(f *obj.File, other *obj.File) map[string]string {
		at := map[place]string{}
		out := map[string]string{}
		for _, n := range slices.Sorted(maps.Keys(f.Defs)) {
			if d, o := f.Defs[n], other.Defs[n]; d.Atom != nil && o != nil && o.Atom != nil {
				p := place{d.Atom, d.Off}
				if at[p] == "" {
					at[p] = n
				}
				out[n] = at[p]
			}
		}
		return out
	}
	was, is := first(old, new), first(new, old)
	for _, n := range slices.Sorted(maps.Keys(was)) {
		if was[n] != is[n] {
			l.reason("%s stands for something else now (an alias)", n)
		}
	}
}

// checkStatics refuses to add or remove one of several static variables with
// the same name in one function. Compilers number them, so it could get the
// value of another one.
func (l *linker) checkStatics(source string, old, new *obj.File) {
	count := func(f *obj.File) map[string]int {
		out := map[string]int{}
		for _, a := range f.Atoms {
			if a.Kind == obj.Text || a.Kind == obj.ROData {
				continue
			}
			if s, ok := obj.Static(a.Name()); ok {
				out[s]++
			}
		}
		return out
	}
	if l.Optimised[source] {
		for _, a := range append(slices.Clone(old.Atoms), new.Atoms...) {
			if s, ok := obj.Static(a.Name()); ok && a.Kind != obj.Text && a.Kind != obj.ROData && strings.HasSuffix(s, "@") {
				l.reason("the compiler only numbered the variable %s, and it isn't clear which is which now", strings.TrimSuffix(s, "@"))
			}
		}
	}
	was, is := count(old), count(new)
	for _, a := range new.Atoms {
		if s, ok := obj.Static(a.Name()); ok && was[s] > 0 && is[s] > 0 && was[s] != is[s] {
			l.reason("there are several static variables like %s, and one was added or removed", a.Name())
		}
	}
}

// checkNew refuses a new function or variable if the program did without it,
// or uses the one of a library.
func (l *linker) checkNew(source string, old, new *obj.File) {
	fresh := l.unknown(old, new)
	weak, library := l.without(fresh, new)
	for _, n := range weak {
		l.reason("the program was linked without %s, which is in %s now", n, filepath.Base(source))
	}
	for _, n := range library {
		l.reason("%s is in %s now, and the program uses the one of a library", n, filepath.Base(source))
	}
	for _, n := range fresh {
		if new.Defs[n].Hidden || new.Defs[n].Weak || slices.ContainsFunc(l.peers, func(p *linker) bool { return p.defines(source, n) }) {
			continue // or a part of both
		}
		if who := l.another(n, false); who != "" {
			l.reason("%s is in %s now, and %s has one too, which the loader may take", n, filepath.Base(source), who)
		}
	}
}

// unknown returns what is new in a file and in the program.
func (l *linker) unknown(old, new *obj.File) (out []string) {
	for _, n := range slices.Sorted(maps.Keys(new.Defs)) {
		if new.Defs[n].Atom != nil && new.Defs[n].Global && old.Defs[n] == nil && l.Globals[n] == nil {
			out = append(out, n)
		}
	}
	return out
}

// without returns those of a file's names that the program uses already: it did
// without them, or has them from a library.
func (l *linker) without(names []string, new *obj.File) (weak, library []string) {
	if len(names) == 0 {
		return nil, nil
	}
	for _, p := range append([]*linker{l}, l.peers...) {
		if p != l && !l.Lasting {
			continue // the loader looks into a library like this one last
		}
		for _, src := range slices.Sorted(maps.Keys(p.Objects)) {
			for _, a := range p.Objects[src].Atoms {
				for _, r := range a.Relocs {
					if r.Sym == nil || r.Sym.Atom != nil || !slices.Contains(names, r.Sym.Name) || p.Globals[r.Sym.Name] != nil || a.Name() != "" && p.Program.find(src, a) == nil {
						continue
					}
					d := new.Defs[r.Sym.Name]
					if p != l && d.Hidden || slices.Contains(weak, r.Sym.Name) || slices.Contains(library, r.Sym.Name) {
						continue
					}
					if d.Weak && !r.Sym.Weak && (strings.HasPrefix(r.Sym.Name, "_Z") || strings.HasPrefix(r.Sym.Name, "__Z")) {
						continue // a template or an inline function is the same one in the library
					}
					if r.Sym.Weak {
						weak = append(weak, r.Sym.Name)
					} else {
						library = append(library, r.Sym.Name)
					}
				}
			}
		}
	}
	return weak, library
}

// checkGone refuses to take out a function or variable if the program would use
// another one of that name then.
func (l *linker) checkGone(source string, old, new *obj.File) {
	for _, n := range slices.Sorted(maps.Keys(old.Defs)) {
		if d := old.Defs[n]; !d.Global || d.Weak || new.Defs[n] != nil || l.Globals[n] == nil {
			continue
		}
		weak, moved := "", false
		for src, f := range l.objects {
			if d := f.Defs[n]; src != source && d != nil && d.Global {
				weak, moved = filepath.Base(src), moved || !d.Weak || l.oldFP(src, n) != f.Fingerprint(d.Atom)
			}
		}
		if moved {
			continue
		}
		if who := cmp.Or(weak, l.another(n, true)); who != "" {
			l.reason("%s isn't in %s any more, and %s has one too, which the program would use then", n, filepath.Base(source), who)
		}
	}
}

func (l *linker) another(name string, gone bool) string {
	if l.Another == nil {
		return ""
	}
	who, err := l.Another(name, gone)
	if err != nil {
		l.reason("%v", err)
	}
	return who
}

func (l *linker) defines(source, name string) bool {
	f := l.objects[source]
	return f != nil && f.Defs[name] != nil
}

// unused reports whether the program uses another library's copy of a function,
// and that one isn't made from the same source.
func (l *linker) unused(k *Known, source string, a *obj.Atom) bool {
	at, err := l.at(k, 0)
	if err != nil {
		l.reason("%v", err)
	}
	if err != nil || at == k.Addr {
		return false
	}
	p, _ := l.theirs(k, k.Bind)
	if p == nil {
		return true
	}
	if a.Names[0].Weak { // in a header
		for src, f := range p.objects {
			if d := f.Defs[k.Bind]; d != nil && d.Weak && p.Unsure[src] == nil {
				return false
			}
		}
	}
	return !p.defines(source, k.Bind) || p.Unsure[source] != nil
}

// replaceable reports whether a function can jump to its new version.
func (l *linker) replaceable(source string, k *Known, f *obj.File, a *obj.Atom) bool {
	why := l.Entry(source, k, a.Name())
	inner := f.Enters(a)
	switch {
	case l.unused(k, source, a):
		l.reason("another library or the program itself has %s too, and the loader took that one", a.Name())
	case why != "":
		l.reason("%s", why)
	case k.Picks || slices.ContainsFunc(a.Names, func(s *obj.Sym) bool { return s.Picks }):
		l.reason("%s ran at startup, to pick a function (ifunc or target_clones)", a.Name())
	case constructor(f, a):
		l.reason("%s ran at startup (a constructor function), and changed", a.Name())
	case a.KeepsLabels(l.JumpSize == 4):
		l.reason("%s may keep addresses of its labels (&&label), which are in its old code", a.Name())
	case inner != nil:
		l.reason("%s goes to a label of %s, which is in its old code", inner.Name(), a.Name())
	default:
		return true
	}
	return false
}

func constructor(f *obj.File, fn *obj.Atom) bool {
	return slices.ContainsFunc(f.Atoms, func(a *obj.Atom) bool {
		return a.Kind == obj.Init && !strings.Contains(a.Section, "fini") && !strings.Contains(a.Section, "term") &&
			slices.ContainsFunc(a.Relocs, func(r obj.Reloc) bool { return r.Sym != nil && r.Sym.Atom == fn })
	})
}

var kinds = map[obj.Kind]string{obj.ROData: "a constant", obj.Data: "a variable", obj.BSS: "a variable", obj.TLS: "thread-local"}

// checkKind refuses a variable whose memory is of another kind now, so that its
// value would be lost. A variable can become a constant.
func (l *linker) checkKind(source string, a *obj.Atom) {
	for _, n := range a.Names {
		k := l.table(source, n.Global)[n.Name]
		if k == nil || k.FP == "" {
			continue
		}
		was, is := kinds[k.Kind], kinds[a.Kind]
		if was != is && was != "" && is != "" && (was != "a variable" || is != "a constant") {
			l.reason("%s was %s in the program, and is %s now", a.Name(), was, is)
			return
		}
	}
}

// checkPlace refuses a variable that doesn't fit where it is. The debug
// information doesn't have those that compilers make.
func (l *linker) checkPlace(k *Known, source string, a *obj.Atom) {
	if l.JumpSize != 5 || a.Kind == obj.Text || a.Kind == obj.ROData {
		return // Mach-O doesn't say how large and how aligned they are
	}
	l.checkSize(source, a)
	align := uint64(1) // it was in another file
	if defines(l.Objects[source], a.Name()) {
		align = l.Objects[source].Defs[a.Name()].Atom.Align
	} else if k.Size != 0 && k.Size < a.Size {
		l.reason("the size of %s changed", a.Name())
	}
	if a.Kind != obj.TLS && align < a.Align && k.Addr%a.Align != 0 {
		l.reason("%s has to be at a multiple of %d now", a.Name(), a.Align)
	}
}

// labels reports whether data is the table of labels that a function jumps to.
// Each version of the function needs its own.
func labels(t, fn *obj.Atom) bool { return fn.Kind == obj.Text && t.Labels(fn) }

func (l *linker) checkStack(old, new *obj.File) {
	if new.ExecStack && !old.ExecStack && !l.ExecStack {
		l.reason("the address of a nested function is used, and the program can't run code on its stack")
	}
}

// wrapped is the error for a function that calls may go around.
func (l *linker) wrapped(name string) error {
	for _, l := range append([]*linker{l}, l.peers...) {
		if l.Globals["__wrap_"+name] != nil {
			return fmt.Errorf("the program has __wrap_%s, so the linker may have calls of %s go there (--wrap)", name, name)
		}
	}
	return nil
}

// labelsMoved reports whether a variable is the table of labels of a function
// that changed, which gets a new table.
func (l *linker) labelsMoved(source string, t *obj.Atom, f *obj.File) bool {
	return slices.ContainsFunc(t.Relocs, func(r obj.Reloc) bool {
		fn := r.Sym.Atom
		return fn != nil && labels(t, fn) && l.oldFP(source, fn.Name()) != f.Fingerprint(fn)
	})
}

// checkOnce notes the static variables of a changed function that are set up
// in another way now. The program has them already.
func (l *linker) checkOnce(source string, f *obj.File, fn *obj.Atom) {
	old := l.Objects[source]
	if old == nil || old.Defs[fn.Name()] == nil || old.Defs[fn.Name()].Atom == nil {
		return
	}
	for _, n := range otherwise(old.Once(old.Defs[fn.Name()].Atom), f.Once(fn)) {
		if !slices.Contains(l.patch.Kept, n) {
			l.patch.Kept = append(l.patch.Kept, n)
		}
	}
}

// Unset is a variable of a function that nothing sets up any more, because its
// initial value is a constant now. Guard says whether that was done.
type Unset struct {
	Name  string
	Guard *Known
}

func (l *linker) checkUnset(source string, f *obj.File, a *obj.Atom) {
	variable, thread := strings.CutSuffix(a.Name(), "$tlv$init")
	old, name := l.Objects[source], guardOf(variable)
	if old == nil || old.Defs[name] == nil || f.Defs[name] != nil {
		return
	}
	k := l.table(source, old.Defs[name].Global)[name]
	if k != nil && (k.TLS || thread) {
		l.reason("the initial value of %s is a constant now, and threads that haven't used it yet wouldn't get it", variable)
		return
	}
	l.patch.Unset = append(l.patch.Unset, Unset{a.Name(), k})
}

// Initials lists the variables that another version of a file sets up otherwise.
func Initials(was, is *obj.File) (out []string) {
	for _, a := range is.Atoms {
		n := a.Name()
		old := was.Defs[n]
		if n == "" || old == nil || old.Atom == nil {
			continue
		}
		switch a.Kind {
		case obj.Data, obj.BSS, obj.TLS:
			if !obj.IsVTable(n) && !obj.IsTypeInfo(n) && was.Fingerprint(old.Atom) != is.Fingerprint(a) {
				out = append(out, strings.TrimSuffix(n, tlvInit))
			}
		case obj.Text:
			out = append(out, otherwise(was.Once(old.Atom), is.Once(a))...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func otherwise(was, is map[string]string) (out []string) {
	for _, g := range slices.Sorted(maps.Keys(is)) {
		if was[g] != "" && was[g] != is[g] {
			out = append(out, strings.Replace(g, "_ZGV", "_Z", 1))
		}
	}
	return out
}
