package link

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// ThreadLocals is the size of the block that each thread has for the
// thread-locals of patches.
const ThreadLocals = 256 << 10

// A ThreadLocal is the initial value of a new thread-local: Size bytes at
// Addr, for Offset in the block of each thread.
type ThreadLocal struct{ Offset, Addr, Size uint64 }

// inBlock marks the address of a new thread-local as an offset in the block.
// On x86-64, those of the program are negative.
const inBlock = 1 << 62

// blockModule stands for the module of new thread-locals.
const blockModule = ^uint64(0)

func blockOffset(v uint64) (uint64, bool) { return v &^ inBlock, v>>62 == 1 }

// tlvInit ends the name of what such a variable starts with.
const tlvInit = "$tlv$init"

// isDescriptor recognizes what macOS code reaches a thread-local through.
func isDescriptor(a *obj.Atom) bool { return a.Kind == obj.TLS && a.Section == "__thread_vars" }

// newThreadLocal loads a thread-local that the program doesn't have.
func (l *linker) newThreadLocal(f *obj.File, source string, a *obj.Atom) (uint64, error) {
	if l.absent[source][a.Name()] {
		return 0, lostError(a.Name())
	}
	if k, in, err := l.livingThreadLocal(a); err != nil {
		return 0, err
	} else if k != nil && isDescriptor(a) {
		l.use(in)
		return k.Addr, nil
	} else if k != nil {
		return 0, fmt.Errorf("hcc doesn't know where the thread-local variable %s of a library is", a.Name())
	}
	if l.Library {
		return 0, fmt.Errorf("new thread-local variable in a library: %s", a.Name())
	}
	if v, err := l.agent(); err != nil {
		return 0, err
	} else if v == 0 {
		return 0, fmt.Errorf("new thread-local variable: %s", a.Name())
	}
	if a.Align > 4096 {
		return 0, fmt.Errorf("the alignment of the new thread-local %s is too large", a.Name())
	}
	pl := l.load(f, source, a)
	if isDescriptor(a) {
		return pl.addr, nil
	}
	return pl.block | inBlock, nil
}

// livingThreadLocal finds the copy of another module that the loader would have
// this one use.
func (l *linker) livingThreadLocal(a *obj.Atom) (*Known, *linker, error) {
	if len(a.Names) == 0 || !a.Names[0].Weak || !visible(a.Names[0]) {
		return nil, nil, nil
	}
	k, in, _, err := l.living(a.Names[0])
	if err == nil && k != nil {
		if _, ok := blockOffset(k.Addr); ok && !isDescriptor(a) {
			err = fmt.Errorf("new thread-local variable in a library: %s", a.Name())
		}
	}
	return k, in, err
}

// agent returns the agent's function that finds the block of a thread, or 0
// if it has none.
func (l *linker) agent() (uint64, error) {
	if runtime.GOOS == "darwin" {
		return l.lookup("_hotcraft_tls")
	}
	return l.lookup("hotcraft_tls")
}

// inBlocks gives a loaded thread-local its place in the blocks.
func (l *linker) inBlocks(pl *place) {
	l.blocks = align(l.blocks, max(pl.atom.Align, 1))
	pl.block = l.blocks
	l.blocks += pl.atom.Size
	l.patch.ThreadLocals = append(l.patch.ThreadLocals, ThreadLocal{pl.block, pl.addr, pl.atom.Size})
}

// checkAccess refuses code that reaches a new thread-local in a way for which
// each thread would need the same distance from the thread pointer to it.
func (l *linker) checkAccess(pl *place, r obj.Reloc) error {
	if r.Kind == obj.TPOffGOT32 || r.Kind == obj.TPOff32 || pair(r.Kind) {
		module, _, err := l.thread(pl, r.Sym, r)
		if err != nil || module != blockModule {
			return err
		}
	} else {
		return nil
	}
	ok := r.Kind == obj.TLSOff32
	if !ok {
		_, ok = finder(pl.atom, r)
	}
	switch {
	case l.Optimised[pl.source]:
		return fmt.Errorf("new thread-local variable in an optimised file: %s", r.Sym.Name)
	case !ok || r.Kind != obj.TLSPair32 && merged(pl.atom):
		return fmt.Errorf("%s uses the new thread-local variable %s in a way that only works for those of the build", pl.atom.Name(), r.Sym.Name)
	}
	return nil
}

// finder returns the place of the call in the code that has the loader find a
// thread-local. The linker knows the code too, so compilers don't change it.
func finder(a *obj.Atom, r obj.Reloc) (call uint64, ok bool) {
	has := func(from uint64, code string) bool {
		return from < uint64(len(a.Data)) && strings.HasPrefix(string(a.Data[from:]), code)
	}
	switch {
	case r.Kind == obj.TLSPair32 && r.Off >= 4 && has(r.Off-4, "\x66\x48\x8d\x3d") && (has(r.Off+4, "\x66\x66\x48\xe8") || has(r.Off+4, "\x66\x48\xff\x15")):
		call = r.Off + 8
	case r.Kind == obj.TLSModule32 && r.Off >= 3 && has(r.Off-3, "\x48\x8d\x3d") && has(r.Off+4, "\xe8"):
		call = r.Off + 5
	case r.Kind == obj.TLSModule32 && r.Off >= 3 && has(r.Off-3, "\x48\x8d\x3d") && has(r.Off+4, "\xff\x15"):
		call = r.Off + 6
	default:
		return 0, false
	}
	return call, slices.ContainsFunc(a.Relocs, func(c obj.Reloc) bool { return c.Off == call && c.Sym != nil && c.Sym.Name == "__tls_get_addr" })
}

// merged reports whether code finds the thread-locals of a module once and
// then uses several.
func merged(a *obj.Atom) bool {
	var last *obj.Sym
	for _, r := range a.Relocs {
		switch r.Kind {
		case obj.TLSModule32:
			last = r.Sym
		case obj.TLSOff32:
			if last == nil || last.Name != r.Sym.Name || last.Atom != r.Sym.Atom {
				return true
			}
		}
	}
	return false
}
