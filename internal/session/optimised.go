package session

import (
	"cmp"
	"debug/elf"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// merged reports whether the linker makes the code, with that of other files.
func (u *unit) merged() bool {
	i := slices.IndexFunc(u.Args, func(a string) bool { return a == "-flto" || strings.HasPrefix(a, "-flto=") })
	return i >= 0 && slices.Index(u.Args, "-fno-lto") < i
}

// differs says why the module doesn't have the code that this result of an
// optimised file gives, or "". Then nothing is known about what the compiler
// made of its functions.
func (s *Session) differs(p *part, c compiled) string {
	u, m := p.unit, p.in
	name := filepath.Base(u.Source)
	if u.merged() {
		return name + " is built with -flto, which mixes the functions of different files"
	}
	n := m.unlike(u.Source, c.file)
	if n != "" && c.fast && c.file == u.last.file && u.current() {
		if c, err := s.compileWith(s.ctx, u, nil, "", ""); err == nil {
			c.made, c.object = u.made, nil
			u.last, u.past[len(u.past)-1] = c, c
			m.prog.Baseline(u.Source, c.file)
			n = m.unlike(u.Source, c.file)
		}
	}
	if n == "" {
		return ""
	}
	return fmt.Sprintf("the program's code of %s isn't what the command for %s in compile_commands.json gives", n, name)
}

// unlike returns a function of a source that the module has other code of than f, or "".
func (m *module) unlike(source string, f *obj.File) string {
	return m.other(f, func(n *obj.Sym) (uint64, uint64) { return m.find(source, n) })
}

func (m *module) find(source string, n *obj.Sym) (at, size uint64) {
	k := m.prog.Locals[source][n.Name]
	if n.Global {
		k = m.prog.Globals[n.Name]
	}
	if k == nil {
		return 0, 0
	}
	return k.Addr, k.Size
}

// copies lists the inline functions of a file that the module has another file's copy of, and
// those that it doesn't have under their name.
func (m *module) copies(source string, f *obj.File) (others, lost map[string]bool) {
	others, lost = map[string]bool{}, map[string]bool{}
	for _, a := range f.Atoms {
		if a.Kind != obj.Text || a.Name() == "" {
			continue
		}
		switch at, size := m.find(source, a.Names[0]); {
		case size == 0:
			lost[a.Name()] = !a.Names[0].Global
		case a.Names[0].Weak && !a.Matches(m.im.Code(at, size), m.arm64()):
			others[a.Name()] = true
		}
	}
	return others, lost
}

func (m *module) arm64() bool { return m.im.Machine == elf.EM_AARCH64 || runtime.GOOS == "darwin" }

// rebuild compares files with what the options of the build alone give. gcc for arm64 may
// make other code of an optimised file with hcc's own, or the module have an inline function
// of another file.
func (s *Session) rebuild(m *module, is map[string]compiled) {
	if m.im.Machine != elf.EM_AARCH64 {
		return
	}
	sources := map[string]bool{} // by path: whether it's compiled by clang, which expects nothing about registers
	for src := range is {
		u := m.parts[src].unit
		if !m.parts[src].used || !m.prog.Optimised[src] || u.merged() {
			continue
		}
		clang, err := s.isClang(s.ctx, &u.Entry)
		if err != nil {
			continue
		}
		if m.prog.Foreign[src] == "" {
			f := m.prog.Objects[src]
			others, lost := m.copies(src, f)
			if clang || len(others) == 0 {
				continue // see compdb.NoSharing
			}
			m.prog.Rebuilt[src] = link.NewRebuilt(f, f, others, lost)
		}
		sources[src] = clang
	}
	var mu sync.Mutex
	var all sync.WaitGroup
	turn := make(chan bool, max(s.settings.jobs()/2, 1))
	for src, clang := range sources {
		all.Go(func() {
			turn <- true
			defer func() { <-turn }()
			u, c := m.parts[src].unit, is[src]
			by, known, note := s.noted(m.proof, &u.Entry, c)
			if !known {
				by = s.rebuilt(m, u, c, clang)
			}
			if by == nil {
				return
			}
			note(by)
			mu.Lock()
			defer mu.Unlock()
			m.prog.Foreign[src], m.prog.Rebuilt[src] = "", by
		})
	}
	all.Wait()
}

// rebuilt compiles a file with just the options of the build, and returns nil if that
// doesn't give the code of the program either.
func (s *Session) rebuilt(m *module, u *unit, c compiled, clang bool) *link.Rebuilt {
	var is, careful compiled
	var err, cerr error
	var both sync.WaitGroup
	compile := func(more ...string) (compiled, error) {
		return s.compileAsBuilt(s.despite(), cmp.Or(s.basis, s.learned), u, c, more...)
	}
	both.Go(func() { is, err = compile() })
	if !clang {
		both.Go(func() { careful, cerr = compile(compdb.NoSharing) })
	}
	both.Wait()
	if err != nil || m.unlike(u.Source, is.file) != "" {
		return nil
	}
	if clang {
		return link.NewRebuilt(is.file, is.file, nil, nil)
	}
	others, lost := m.copies(u.Source, is.file)
	if cerr != nil {
		careful.file = nil
	}
	return link.NewRebuilt(is.file, careful.file, others, lost)
}

// other returns a function of a file that the module has other code of, or "".
func (m *module) other(f *obj.File, find func(*obj.Sym) (at, size uint64)) string {
	for _, a := range f.Atoms {
		if a.Kind != obj.Text || a.Name() == "" || a.Names[0].Weak {
			continue // the module may have another file's copy of a weak one
		}
		if at, size := find(a.Names[0]); size > 0 && !a.Matches(m.im.Code(at, size), m.arm64()) {
			return a.Name()
		}
	}
	return ""
}

// misfits says why the module has other code than this result, or "". That is
// only looked at if something was done to its files since the module was built.
// They may still be the same: a project that was copied, for example.
func (s *Session) misfits(m *module, e *member, c compiled) string {
	u, built := e.of, m.builtFrom(e.of).UnixNano()
	files := slices.Sorted(maps.Keys(c.made))
	moved := slices.DeleteFunc(slices.Clone(files), func(f string) bool { return touched(f) <= built && !s.doubt.of(f) })
	doubted := slices.ContainsFunc(moved, func(f string) bool { return s.doubt.of(f) })
	differs := func(c compiled) bool {
		return m.other(c.file, func(n *obj.Sym) (uint64, uint64) {
			y := e.locals[n.Name]
			if n.Global {
				y = m.im.Globals[n.Name]
			}
			return y.Addr, y.Size
		}) != ""
	}
	if len(moved) == 0 || !maps.Equal(c.made, versions(files)) {
		return ""
	}
	// The code of a function doesn't show which part of a global it uses.
	retyped := func(compiled) bool { return false }
	made, _ := m.im.MadeFrom(e.Made(), e.unit)
	if made {
		if was, _, err := layout.Read(e.Made(), u.text); err == nil {
			retyped = func(c compiled) bool { return len(layout.Changed(was, c.types)) > 0 }
		}
	}
	if !doubted && !retyped(c) && !differs(c) {
		return ""
	}
	as := u.as(*u.usual(), nil)
	as.Exact, as.Unsplit = true, doubted && made
	if c, err := s.compileWith(s.despite(), as, nil, "", ""); err == nil && !retyped(c) && (as.Unsplit && sameObject(e.Made(), c.file) || !as.Unsplit && !differs(c)) {
		return ""
	}
	s.moves.Lock()
	defer s.moves.Unlock()
	s.misplaced = append(s.misplaced, moved...)
	return fmt.Sprintf("%s wasn't built from %s as it is now", m.name(), filepath.Base(e.Source))
}

func sameObject(path string, f *obj.File) bool {
	was, err := obj.Open(path)
	if err != nil {
		return false
	}
	pairs, why := obj.Same(was, f)
	return why == "" && len(pairs) == 0
}

// elsewhere says why a change to these headers can't get into the whole
// program, or "".
func (s *Session) elsewhere(files map[string]bool) string {
	known := map[string]bool{}
	for _, u := range s.units {
		known[u.Source] = true
	}
	for f := range files {
		if known[f] {
			continue
		}
		for _, im := range s.allImages() {
			if n := im.Copies(f, known); n != "" {
				return fmt.Sprintf("%s has its own copy of code from %s, and isn't in compile_commands.json", filepath.Base(n), filepath.Base(f))
			}
		}
	}
	return ""
}

// allImages returns the files of all that the program has loaded, except for the
// system's: some may have no source that hcc knows.
func (s *Session) allImages() []*image.Image {
	var out []*image.Image
	for _, m := range s.modules() {
		out = append(out, m.im)
	}
	for _, l := range s.loaded {
		if s.images[l.ID] != nil || l.From == s.Conn.Exe || system(l.Path) {
			continue
		}
		im, ok := s.strange[l.ID]
		if !ok {
			if s.strange == nil {
				s.strange = map[uint64]*image.Image{}
			}
			im = openLibrary(l.Path)
			s.strange[l.ID] = im
		}
		if im != nil {
			out = append(out, im)
		}
	}
	return out
}

func codes(spans []link.Span) []pause.Code {
	var out []pause.Code
	for _, s := range spans {
		out = append(out, pause.Code{From: s.From, To: s.To, Name: s.Name})
	}
	return out
}

// counting is the code of the stubs that count calls. A thread in one is about to
// run the old code of a function.
func (s *Session) counting() []pause.Code {
	var out []pause.Code
	for _, c := range s.calls.code {
		out = append(out, pause.Code{From: c.from + 1, To: c.to, Name: "a function"})
	}
	return out
}

// inUse turns the reason why a patch had to wait too long into a refusal.
func inUse(avoid []link.Span, err error) error {
	var u *pause.InUse
	switch {
	case errors.As(err, &u):
		if i := slices.IndexFunc(avoid, func(a link.Span) bool { return a.From == u.From && a.To == u.To }); i >= 0 && avoid[i].Result != "" {
			return &link.Restart{Reasons: demangle([]string{u.Name + " is running and may go on with an earlier result of " + avoid[i].Result})}
		}
		return &link.Restart{Reasons: demangle([]string{u.Name + " is running, and its old code doesn't go with the new"})}
	case errors.Is(err, agent.ErrBlind):
		return &link.Restart{Reasons: []string{"the change needs a moment when none of the changed functions run, and " + err.Error()}}
	}
	return err
}

// settle finds out which old code no thread is in any more. Later saves need not
// look for it then, which they can't do while a debugger is attached.
func (s *Session) settle() {
	if s.pauser == nil {
		if runtime.GOOS == "darwin" {
			s.settleHere()
		}
		return
	}
	var busy, old []link.Span
	for _, m := range s.modules() {
		old = append(old, m.prog.Old()...)
	}
	for len(old) > 0 {
		_, err := s.Conn.Stop(s.pauser, nil, func() error {
			return s.Conn.Outside(s.pauser, append(codes(old), s.counting()...), time.Time{})
		})
		var u *pause.InUse
		if err == nil && !s.Conn.Forks.None() {
			return
		} else if err == nil {
			for _, m := range s.modules() {
				m.prog.Left(busy)
			}
			return
		} else if !errors.As(err, &u) {
			return
		}
		i := slices.IndexFunc(old, func(o link.Span) bool { return o.From == u.From && o.To == u.To })
		if i < 0 {
			return
		}
		busy, old = append(busy, old[i]), slices.Delete(old, i, i+1)
	}
}

// settleHere is settle for a program that only its agent can stop.
func (s *Session) settleHere() {
	var old []link.Span
	for _, m := range s.modules() {
		old = append(old, m.prog.Old()...)
	}
	if len(old) == 0 {
		return
	}
	stacks, err := s.stacks()
	in := func(from, to uint64) bool {
		return slices.ContainsFunc(stacks, func(t pause.Stack) bool {
			return slices.ContainsFunc(t.At, func(at uint64) bool { return at >= from && at <= to })
		})
	}
	if err != nil || slices.ContainsFunc(stacks, func(t pause.Stack) bool { return t.Cut }) ||
		slices.ContainsFunc(s.counting(), func(c pause.Code) bool { return in(c.From, c.To) }) || !s.Conn.Forks.None() {
		return
	}
	busy := slices.DeleteFunc(old, func(o link.Span) bool { return !in(o.From, o.To) })
	for _, m := range s.modules() {
		m.prog.Left(busy)
	}
}
