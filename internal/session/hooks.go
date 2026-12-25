package session

import (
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
	hookRoom  = 1 << 20 // for what the hooks are told, at the end of the data pool
)

// ErrWaiting means that the program didn't call hotcraft_frame() in time. The
// patch can be tried again when Held says that it has.
var ErrWaiting = errors.New("waiting for hotcraft_frame(): the program is only patched when it calls it")

// HookEnded means that the program ended in one of its hooks.
type HookEnded struct{ Hook string }

func (e *HookEnded) Error() string { return "the program ended in the hook " + e.Hook }

type hooks struct {
	armed   uint64 // where the program's hotcraft_at_frame was set
	holding bool   // or trying to
	stuck   string // the hook that hasn't returned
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

// hooksOf returns all hooks of a file, if the program was built from it.
func hooksOf(u *unit, f *obj.File) []string {
	if !u.used {
		return nil
	}
	return append(hooksIn(f, before), hooksIn(f, after)...)
}

// live returns the hooks that the program has now, by name.
func (s *Session) live() (map[string]uint64, error) {
	out := map[string]uint64{}
	for _, u := range s.units {
		for _, n := range hooksOf(u, s.prog.Objects[u.Source]) {
			k := s.prog.Globals[n]
			if k == nil {
				return nil, &link.Restart{Reasons: []string{"the linker left the hook " + hookName(n) + " out of the program"}}
			}
			out[n] = k.Addr
		}
	}
	return out, nil
}

func hookName(symbol string) string {
	n := strings.TrimLeft(symbol, "_")
	return strings.TrimPrefix(strings.TrimPrefix(n, before), after)
}

// changedHooks says what a save did to the hooks, except for their code.
func changedHooks(was, is map[string]uint64) (out []string) {
	for n := range is {
		if was[n] == 0 {
			out = append(out, "added the hook "+hookName(n))
		}
	}
	for n := range was {
		if is[n] == 0 {
			out = append(out, "removed the hook "+hookName(n))
		}
	}
	slices.Sort(out)
	return out
}

// arm connects the program's hotcraft_frame() to the agent.
func (s *Session) arm() error {
	k := s.prog.Globals[symbol(atFrame)]
	if k == nil || k.Addr == s.hooks.armed {
		return nil
	}
	s.hooks.armed = k.Addr
	return s.Conn.Write(k.Addr, binary.LittleEndian.AppendUint64(nil, s.Conn.AtFrame), false)
}

// framed reports whether some code of the program calls hotcraft_frame().
func (s *Session) framed() bool {
	name := symbol(frame)
	return slices.ContainsFunc(s.units, func(u *unit) bool {
		f := s.prog.Objects[u.Source]
		return u.used && f.Defs[name] != nil && slices.ContainsFunc(f.Atoms, func(a *obj.Atom) bool {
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
	if s.hooks.armed == 0 {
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

func (s *Session) release() {
	if s.hooks.holding && s.Conn.Release() == nil {
		s.hooks.holding = false
	}
}

// runHooks runs the hooks of one kind, in the order of their names.
func (s *Session) runHooks(kind string, live map[string]uint64, a about, failed bool) error {
	var names []string
	for n := range live {
		if strings.HasPrefix(n, symbol(kind)) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil
	}
	slices.Sort(names)
	arg := s.prog.DataEnd
	if err := s.Conn.Write(arg, patchInfo(arg, a, failed), false); err != nil {
		return err
	}
	for _, n := range names {
		done, err := s.Conn.Call(live[n], arg, hookTime)
		if err != nil {
			return &HookEnded{hookName(n)}
		}
		if !done {
			s.hooks.stuck = hookName(n)
			nothing := ""
			if kind == before {
				nothing = ", so nothing was patched"
			}
			return fmt.Errorf("the hook %s hasn't returned after %v%s", s.hooks.stuck, hookTime, nothing)
		}
	}
	return nil
}

// patchInfo is a struct hotcraft_patch at the address at, with what it points to.
func patchInfo(at uint64, a about, failed bool) []byte {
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
		if text+uint64(len(chars)+len(n)) >= at+hookRoom-uint64(len(names)) {
			n = ""
		}
		b = le.AppendUint64(b, text+uint64(len(chars)))
		chars = append(append(chars, n...), 0)
	}
	return append(b, chars...)
}
