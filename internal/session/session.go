// Package session runs a program and patches it as its sources change.
package session

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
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

type unit struct {
	compdb.Entry
	deps  []string
	types layout.Types
	n     int // compiles so far
}

type Session struct {
	Cmd  *exec.Cmd // nil when attached
	Conn *agent.Conn

	pauser   pause.Pauser // nil if the agent stops the threads
	fallback string       // why it isn't used, once known

	units []*unit
	prog  *link.Program
	tmp   string
	sock  net.Listener

	replaced map[uint64]*replaced // by the address of the program's own copy
}

// replaced is a function with old copies. A thread may still be in one.
type replaced struct {
	name string
	old  []span
	live span
}

type span struct{ from, to uint64 }

// Result says what a save did.
type Result struct {
	Patched []string // demangled
	Added   []string
	Kept    []string // variables that keep their value although their initial value changed
	Compile time.Duration
	Link    time.Duration
	Load    time.Duration
	Stopped time.Duration // how long the program stood still
	Jumps   [][2]uint64   // old function and new code
	Signals string        // why threads were paused with signals, if they were
	funcs   []uint64
}

// CompileError is a save that doesn't compile. The program keeps running.
type CompileError struct{ Output string }

func (e *CompileError) Error() string { return e.Output }

// Prepare compiles every source file as it is now, to compare saves with.
func Prepare(db string, exe string) (*Session, error) {
	entries, err := compdb.Load(db)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("compile_commands.json lists no C or C++ files")
	}
	s := &Session{}
	if s.tmp, err = os.MkdirTemp("", "hotcraft-"); err != nil {
		return nil, err
	}
	im, err := image.Open(exe)
	if err != nil {
		return nil, err
	}
	s.prog = &link.Program{Globals: map[string]*link.Known{}, Locals: map[string]map[string]*link.Known{}, Objects: map[string]*obj.File{}, JumpSize: 4}
	if runtime.GOARCH == "amd64" {
		s.prog.JumpSize = 5
	}
	known := func(y image.Sym) *link.Known {
		if y.TLS {
			return &link.Known{Addr: y.Addr + uint64(im.TPOff)}
		}
		return &link.Known{Addr: y.Addr, Size: y.Size}
	}
	for n, y := range im.Globals {
		s.prog.Globals[n] = known(y)
	}
	built, err := os.Stat(exe)
	if err != nil {
		return nil, err
	}
	for i := range entries {
		u := &unit{Entry: entries[i]}
		s.units = append(s.units, u)
		locals, err := im.Locals(u.Source)
		if err != nil {
			return nil, err
		}
		t := map[string]*link.Known{}
		for n, y := range locals {
			if im.Globals[n].Addr != y.Addr {
				t[n] = known(y)
			}
		}
		s.prog.Locals[u.Source] = t
	}
	objs, err := s.compile(s.units)
	if err != nil {
		return nil, err
	}
	for i, u := range s.units {
		for _, d := range append(u.deps, u.Source) {
			if fi, err := os.Stat(d); err == nil && fi.ModTime().After(built.ModTime()) {
				return nil, fmt.Errorf("%s was changed after %s was built; build it again first", d, exe)
			}
		}
		s.prog.Baseline(u.Source, objs[i].file)
		u.types = objs[i].types
	}
	return s, nil
}

// Wait waits for the program to end. Nothing else may wait for it.
func (s *Session) Wait() error { return pause.Wait(s.Cmd) }

// Redirect makes old functions jump to new code. It returns how long the
// program stood still.
func (s *Session) Redirect(pairs [][2]uint64) (time.Duration, error) {
	return s.Conn.Redirect(pairs, s.prog.JumpSize, s.pauser, &s.fallback)
}

// Running returns which of the functions a save replaced still run their old
// code somewhere. A call that began before the save goes on with it. Asked
// some time later, these are loops that don't end.
func (s *Session) Running(r *Result) []string {
	var at []uint64
	var err error
	switch {
	case runtime.GOOS == "darwin":
		at, err = s.Conn.Stacks()
	case s.pauser != nil && s.fallback == "":
		at, err = s.pauser.Stacks(s.Conn.Pool)
	}
	if err != nil {
		return nil // it only costs a hint
	}
	var out []string
	for _, f := range r.funcs {
		if f := s.replaced[f]; slices.ContainsFunc(at, func(pc uint64) bool {
			return slices.ContainsFunc(f.old, func(o span) bool { return pc > o.from && pc <= o.to })
		}) {
			out = append(out, f.name)
		}
	}
	return demangle(out)
}

func (s *Session) Close() {
	if s.pauser != nil {
		s.pauser.Close()
	}
	if s.Conn != nil {
		s.Conn.Close()
	}
	if s.sock != nil {
		s.sock.Close()
	}
	os.RemoveAll(s.tmp)
}

// Start runs the program with the agent preloaded.
func (s *Session) Start(args []string) error {
	lib, err := agent.Library()
	if err != nil {
		return err
	}
	path := filepath.Join(s.tmp, "s")
	if s.sock, err = net.Listen("unix", path); err != nil {
		return err
	}
	s.Cmd = exec.Command(args[0], args[1:]...)
	s.Cmd.Stdin, s.Cmd.Stdout, s.Cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	preload := "LD_PRELOAD="
	if runtime.GOOS == "darwin" {
		preload = "DYLD_INSERT_LIBRARIES="
	}
	s.Cmd.Env = append(os.Environ(), "HOTCRAFT_SOCKET="+path, preload+lib)
	if err := s.Cmd.Start(); err != nil {
		return err
	}
	return s.connect(10 * time.Second)
}

func (s *Session) connect(wait time.Duration) error {
	s.sock.(*net.UnixListener).SetDeadline(time.Now().Add(wait))
	c, err := agent.Accept(s.sock)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return fmt.Errorf("the program didn't load hotcraft's agent (is it statically linked, or signed with the hardened runtime?)")
		}
		return err
	}
	s.Conn = c
	if runtime.GOOS == "linux" {
		tid, err := c.Thread()
		if err != nil {
			return err
		}
		if os.Getenv("HOTCRAFT_PAUSE") == "signals" { // for tests
			s.fallback = "HOTCRAFT_PAUSE=signals"
		} else if s.pauser = pause.New(int(c.PID), tid); s.pauser == nil {
			s.fallback = "this kernel has no pidfd_open"
		}
	}
	p := s.prog
	p.Lookup = c.Dlsym
	p.Page = c.Page
	p.Code, p.CodeEnd = c.Pool, c.Pool+c.PoolSize/2
	p.DataAt, p.DataEnd = c.Pool+c.PoolSize/2, c.Pool+c.PoolSize
	slide := func(t map[string]*link.Known) {
		for _, k := range t {
			if k.Size != 0 || runtime.GOOS == "darwin" || int64(k.Addr) > 0 {
				k.Addr += c.Slide
			}
		}
	}
	slide(p.Globals)
	for _, t := range p.Locals {
		slide(t)
	}
	return nil
}

type compiled struct {
	file  *obj.File
	types layout.Types
}

func (s *Session) compile(units []*unit) ([]compiled, error) {
	out := make([]compiled, len(units))
	errs := make([]error, len(units))
	sem := make(chan struct{}, max(1, runtime.NumCPU()-2))
	var wg sync.WaitGroup
	for i, u := range units {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i], errs[i] = s.compileOne(u, i)
		}()
	}
	wg.Wait()
	return out, errors.Join(errs...)
}

func (s *Session) compileOne(u *unit, i int) (c compiled, err error) {
	dir, err := os.MkdirTemp(s.tmp, "o")
	if err != nil {
		return c, err
	}
	defer os.RemoveAll(dir)
	o, deps := filepath.Join(dir, "a.o"), filepath.Join(dir, "a.d")
	args := u.Command(o, deps)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = u.Dir
	if b, err := cmd.CombinedOutput(); err != nil {
		if len(b) == 0 {
			return c, fmt.Errorf("%s: %w", args[0], err)
		}
		return c, &CompileError{strings.TrimSpace(string(b))}
	}
	u.deps = compdb.Deps(deps, u.Dir)
	var wg sync.WaitGroup
	var terr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.types, terr = layout.Read(o)
	}()
	c.file, err = obj.Open(o)
	wg.Wait()
	return c, errors.Join(err, terr)
}

// Files lists the files whose change matters.
func (s *Session) Files() []string {
	seen := map[string]bool{}
	var out []string
	for _, u := range s.units {
		for _, d := range append([]string{u.Source}, u.deps...) {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	return out
}

// ErrStale means a source changed while it was compiled. Nothing was done.
var ErrStale = errors.New("a source changed during the compile")

// Patch brings the program up to date with the changed files. If current is
// given, it reports whether they are still as they were before the call.
func (s *Session) Patch(files map[string]bool, current func() bool) (*Result, error) {
	t0 := time.Now()
	var units []*unit
	for _, u := range s.units {
		hit := files[u.Source]
		for _, d := range u.deps {
			hit = hit || files[d]
		}
		if hit {
			units = append(units, u)
		}
	}
	objs, err := s.compile(units)
	if current != nil && !current() {
		return nil, ErrStale
	}
	if err != nil {
		return nil, err
	}
	res := &Result{Compile: time.Since(t0)}
	t0 = time.Now()
	var reasons []string
	var changes []link.Change
	for i, u := range units {
		for _, n := range layout.Changed(u.types, objs[i].types) {
			r := "the layout of " + n + " changed"
			if v, ok := strings.CutPrefix(n, "variable "); ok {
				r = "the type of " + v + " changed"
			} else if v, ok := strings.CutPrefix(n, "lambda "); ok {
				if runtime.GOOS == "darwin" && strings.HasPrefix(v, "_Z") {
					v = "_" + v // c++filt expects the symbol, not the C++ name
				}
				r = "the captures of a lambda changed: " + v
			}
			reasons = append(reasons, r)
		}
		changes = append(changes, link.Change{Source: u.Source, New: objs[i].file})
	}
	if len(reasons) > 0 {
		// A changed type also changes the variables and lambdas that hold it.
		slices.Sort(reasons)
		reasons = slices.Compact(reasons)
		isLayout := func(r string) bool { return strings.HasPrefix(r, "the layout of ") }
		if slices.ContainsFunc(reasons, isLayout) {
			reasons = slices.DeleteFunc(reasons, func(r string) bool { return !isLayout(r) })
		}
		return nil, &link.Restart{Reasons: demangle(reasons)}
	}
	p, err := s.prog.Link(changes)
	if err != nil {
		var re *link.Restart
		if errors.As(err, &re) {
			re.Reasons = demangle(re.Reasons)
		}
		return nil, err
	}
	res.Link = time.Since(t0)
	t0 = time.Now()
	if len(p.Redirects) > 0 {
		if len(p.Data) > 0 {
			if err := s.Conn.Write(p.DataAddr, p.Data, false); err != nil {
				return nil, err
			}
		}
		if err := s.Conn.Write(p.CodeAddr, p.Code, true); err != nil {
			return nil, err
		}
		if p.Unwind != 0 {
			if err := s.Conn.RegisterUnwind(p.Unwind, p.UnwindLen); err != nil {
				return nil, err
			}
		}
		pairs := make([][2]uint64, len(p.Redirects))
		for i, r := range p.Redirects {
			pairs[i] = [2]uint64{r.At, r.To}
		}
		res.Jumps = pairs
		if res.Stopped, err = s.Redirect(pairs); err != nil {
			return nil, err
		}
		res.Signals = s.fallback
		if s.replaced == nil {
			s.replaced = map[uint64]*replaced{}
		}
		for _, r := range p.Redirects {
			f := s.replaced[r.At]
			if f == nil {
				f = &replaced{name: r.Name, live: span{r.At + s.prog.JumpSize, r.At + r.Size}}
				s.replaced[r.At] = f
			}
			f.old = append(f.old, f.live)
			f.live = span{r.To, r.To + r.ToSize}
			res.funcs = append(res.funcs, r.At)
		}
	}
	p.Commit()
	for i, u := range units {
		u.types = objs[i].types
	}
	res.Load = time.Since(t0)
	res.Patched, res.Added, res.Kept = demangle(p.Names()), demangle(p.Added), demangle(p.Kept)
	return res, nil
}

// demangle makes C++ names readable. It leaves them alone if c++filt is
// missing.
func demangle(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	cmd := exec.Command("c++filt")
	cmd.Stdin = strings.NewReader(strings.Join(names, "\n") + "\n")
	b, err := cmd.Output()
	out := strings.Split(strings.TrimSpace(string(b)), "\n")
	if err != nil || len(out) != len(names) {
		return names
	}
	for i := range out {
		if runtime.GOOS == "darwin" && out[i] == names[i] {
			out[i] = strings.TrimPrefix(out[i], "_") // a C function
		}
	}
	return out
}
