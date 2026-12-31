package session

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// The header include/hotcraft.h lets a program choose the moment of a patch,
// and run hooks before and after it. A program without it has none of these
// symbols, and is patched at any time.
const (
	frame   = "hotcraft_frame"
	atFrame = "hotcraft_at_frame" // points to what the agent does in a frame
	before  = "hotcraft_before_"
	after   = "hotcraft_after_"
)

const (
	frameTime = time.Second
	hookTime  = 5 * time.Second
	hookRoom  = 1 << 20 // for what the hooks are told, at most: one half if the patch got in, one if not
)

// ErrWaiting means that the program didn't call hotcraft_frame() in time. The
// patch can be tried again when Held says that it has.
var ErrWaiting = errors.New("waiting for hotcraft_frame(): the program is only patched when it calls it")

// HookEnded means that the program ended in one of its hooks.
type HookEnded struct{ Hook string }

func (e *HookEnded) Error() string { return "the program ended in the hook " + e.Hook }

type hooks struct {
	holding bool            // or trying to
	stuck   string          // the hook that hasn't returned
	later   map[hook]uint64 // to run after the patch under way, even if hotcraft is killed
	moment  agent.Moment
}

// about is what a patch does.
type about struct {
	functions []string
	types     []string // with a new layout, but carried over
	old       *oldCode // what uses their old layout, if there are any
}

// symbol returns the name that a C function has in object files.
func symbol(name string) string {
	if runtime.GOOS == "darwin" {
		return "_" + name
	}
	return name
}

// hooksIn returns a file's hooks of one kind.
func hooksIn(f *obj.File, kind string) (out []string) {
	if f.Defs[symbol(atFrame)] == nil { // it doesn't include the header
		return nil
	}
	for n, d := range f.Defs {
		if strings.HasPrefix(n, symbol(kind)) && d.Atom != nil {
			out = append(out, n)
		}
	}
	return out
}

func hooksOf(f *obj.File) []string { return append(hooksIn(f, before), hooksIn(f, after)...) }

// hook is one of the program or of a library, which can have the same names.
type hook struct {
	name string
	in   *module
}

// live returns where the hooks are that the program has now.
func (s *Session) live() (map[hook]uint64, error) {
	out := map[hook]uint64{}
	for _, p := range s.parts() {
		for _, n := range hooksOf(p.in.prog.Objects[p.unit.Source]) {
			k := p.in.prog.Globals[n]
			if k == nil {
				return nil, &link.Restart{Reasons: []string{"the linker left the hook " + hookName(n) + " out of " + p.in.name()}}
			}
			out[hook{n, p.in}] = k.Addr
		}
	}
	return out, nil
}

func hookName(symbol string) string {
	n := strings.TrimLeft(symbol, "_")
	return strings.TrimPrefix(strings.TrimPrefix(n, before), after)
}

// changedHooks says what a save did to the hooks, except for their code.
func changedHooks(was, is map[hook]uint64) (out []string) {
	for h := range is {
		if was[h] == 0 {
			out = append(out, "added the hook "+hookName(h.name))
		}
	}
	for h := range was {
		if is[h] == 0 {
			out = append(out, "removed the hook "+hookName(h.name))
		}
	}
	slices.Sort(out)
	return out
}

// arm connects hotcraft_frame() to the agent. The program and each library have
// their own one.
func (s *Session) arm() error {
	for _, m := range s.modules() {
		k := m.prog.Globals[symbol(atFrame)]
		if k == nil || k.Addr == m.armed {
			continue
		}
		if err := s.Conn.WriteIn(k.Addr, binary.LittleEndian.AppendUint64(nil, s.Conn.AtFrame)); err != nil {
			return err
		}
		m.armed = k.Addr
	}
	return nil
}

// framed reports whether some code of the program calls hotcraft_frame().
func (s *Session) framed() bool {
	name := symbol(frame)
	return slices.ContainsFunc(s.parts(), func(p *part) bool {
		f := p.in.prog.Objects[p.unit.Source]
		return f.Defs[name] != nil && slices.ContainsFunc(f.Atoms, func(a *obj.Atom) bool {
			return a.Kind == obj.Text && slices.ContainsFunc(a.Relocs, func(r obj.Reloc) bool {
				return r.Sym.Name == name || r.Sym.Atom != nil && r.Sym.Atom != a && r.Sym.Atom.Name() == name
			})
		})
	})
}

// wait waits for a moment when the program can be patched. If the program
// calls hotcraft_frame(), a thread is held there until release.
func (s *Session) wait() error {
	s.hooks.moment = agent.Moment{}
	if !slices.ContainsFunc(s.modules(), func(m *module) bool { return m.armed != 0 }) {
		return nil
	}
	m, err := s.Conn.Hold(false, 0)
	if err != nil {
		return err
	}
	if !m.Ready {
		return fmt.Errorf("the hook %s is still running, since an earlier patch", s.hooks.stuck)
	}
	if !m.Called && !s.framed() {
		return nil
	}
	s.hooks.holding = true
	if m, err = s.Conn.Hold(true, frameTime); err == nil && !m.Ready && len(s.stopped) == 0 {
		err = ErrWaiting
	}
	s.hooks.moment = m
	return err
}

// Held reports whether the program is waiting in hotcraft_frame() for a patch
// that came too early.
func (s *Session) Held() bool {
	m, err := s.Conn.Hold(true, 0)
	return err == nil && (m.Ready || len(s.stopped) > 0)
}

// GiveUp lets the program go on without the patch that Held is about. The next
// one takes it along.
func (s *Session) GiveUp() { s.release() }

func (s *Session) release() {
	if s.hooks.holding && s.Conn.Release() == nil {
		s.hooks.holding = false
	}
}

// told returns the address of what the hooks are told.
func (s *Session) told(failed bool) uint64 {
	if failed {
		return s.hookAt + s.hookSize/2
	}
	return s.hookAt
}

// tell writes what the hooks are told.
func (s *Session) tell(a about) error {
	for _, failed := range []bool{false, true} {
		at := s.told(failed)
		info := patchInfo(at, a, failed, s.hookSize/2)
		if uint64(len(info)) > s.hookSize/2 {
			return errors.New("too many functions changed to tell the hooks about them")
		}
		if err := s.Conn.Write(at, info, false); err != nil {
			return err
		}
	}
	return nil
}

// kindOf returns the hooks of one kind, in the order of their names.
func kindOf(live map[hook]uint64, kind string) (out []hook) {
	for h := range live {
		if strings.HasPrefix(h.name, symbol(kind)) {
			out = append(out, h)
		}
	}
	slices.SortFunc(out, func(a, b hook) int { return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.in.path, b.in.path)) })
	return out
}

// library returns where a hook's library is, or 0 if it is one of the program.
func (s *Session) library(h hook) uint64 {
	if h.in == s.exe {
		return 0
	}
	return h.in.at.From
}

// mark says which hooks still have to run, even if hotcraft is killed: those
// after a patch. It counts from now on, or from the next jump that is written.
func (s *Session) mark(now bool, live map[hook]uint64, failed bool) error {
	var hooks [][3]uint64
	for _, h := range kindOf(live, after) {
		hooks = append(hooks, [3]uint64{live[h], s.told(failed), s.library(h)})
	}
	return s.Conn.Mark(now, hooks, s.memo)
}

// runHooks runs the hooks of one kind. If the program closed a library, the
// error is agent.ErrClosed, and only the hooks of that library didn't run.
func (s *Session) runHooks(kind string, live map[hook]uint64, failed bool) error {
	arg := s.told(failed)
	var gone error
	for _, h := range kindOf(live, kind) {
		done, err := true, error(nil)
		for slices.Contains(s.modules(), h.in) {
			if done, err = s.Conn.Call(live[h], arg, hookTime, s.library(h)); !errors.Is(err, agent.ErrClosed) {
				break
			}
			gone, done = err, true
			if err = s.look(); err != nil {
				return err
			}
		}
		if err != nil {
			return &HookEnded{hookName(h.name)}
		}
		if !done {
			s.hooks.stuck = hookName(h.name)
			nothing := ""
			if kind == before {
				nothing = ", so nothing was patched"
			}
			return fmt.Errorf("the hook %s hasn't returned after %v%s", s.hooks.stuck, hookTime, nothing)
		}
	}
	return gone
}

// patchInfo is a struct hotcraft_patch at the address at, with what it points to.
// Names that don't fit into the room are empty.
func patchInfo(at uint64, a about, failed bool, room uint64) []byte {
	le := binary.LittleEndian
	const size = 40
	names := append(slices.Clone(a.functions), a.types...)
	table := at + size
	text := table + uint64(len(names))*8
	head := []uint64{uint64(len(a.functions)), table, uint64(len(a.types)), table + uint64(len(a.functions))*8, 0}
	if failed {
		head[4] = 1
	}
	var b, chars []byte
	for _, v := range head {
		b = le.AppendUint64(b, v)
	}
	for _, n := range names {
		if text+uint64(len(chars)+len(n))+uint64(len(names)) >= at+room {
			n = ""
		}
		b = le.AppendUint64(b, text+uint64(len(chars)))
		chars = append(append(chars, n...), 0)
	}
	return append(b, chars...)
}
