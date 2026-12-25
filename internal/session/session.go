// Package session runs a program and patches it as its sources change. When
// that isn't possible, it can take over a new build of the program.
package session

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/attach"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/entry"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

type unit struct {
	compdb.Entry
	deps   []string
	types  layout.Types
	used   bool // the program has functions of it
	lost   bool // but its unexported ones and its static variables can't be found
	edited bool // worth a faster compile: saved before, or likely to be

	objects []string // what the project's own build makes from it

	last    compiled           // the latest result
	made    map[string]version // the files it was made from, or nil if they were changing
	pending bool               // the program lacks a change in it
	with    []*unit            // what was refused together with it last
	mistake *CompileError      // why the last compile failed, or nil
	debug   []byte             // the object file that patches were made from last
}

type Session struct {
	Cmd  *exec.Cmd // nil if the program ran before
	Conn *agent.Conn
	Done chan error // gets what waiting for the program returned

	// Rebuilds means that a refused change is not dropped: the caller builds
	// the program, or tries again with the next save.
	Rebuilds bool

	settings Settings
	Inputs   []string // more files to watch, that no compiler reads

	Ahead bool // the program was started with changes that its file lacks

	pauser   pause.Pauser // nil if the agent stops the threads
	fallback string       // why it isn't used, once known

	units  []*unit
	all    union
	others []string // sources that aren't part of the program
	unread unread   // sources that hotcraft can't compile
	prog   *link.Program
	names  map[uint64]string // of the program's functions, for a crash

	stopped map[*Crash]bool // threads that wait after a crash
	early   []*Crash        // those that crashed before the last patch, until Crashed returns them
	next    *build
	disk    *disk
	tmp     string
	sock    net.Listener

	foreign  map[string]string    // the program's files that can't be patched, and why
	replaced map[uint64]*replaced // by the address of the program's own copy
	calls    calls
	patched  []Function

	hooks hooks

	faster faster
	Notice func(string) // told about faster compiles; may be called at any time
}

// replaced is a function with old copies. A thread may still be in one.
type replaced struct {
	name, source string
	old          []span
	live         span
	to           uint64 // where its first bytes jump to
}

type span struct{ from, to uint64 }

// Result says what a save did.
type Result struct {
	Patched []string // demangled
	Added   []string
	Kept    []string // variables that keep their value although their initial value changed
	Compile time.Duration
	Sources int // how many were compiled
	Fast    int // how many of them with precompiled headers
	Link    time.Duration
	Load    time.Duration
	Stopped time.Duration // how long the program stood still
	Jumps   [][2]uint64   // old function and new code
	Signals string        // why threads were paused with signals, if they were
	Notes   []string      // about hooks and changed types
	Unfit   *Unfit        // where the old code may still be in use, or nil
	funcs   []uint64
}

// CompileError is a save that doesn't compile. The program keeps running.
type CompileError struct {
	Output string
	Dir    string // where the compiler ran
}

func (e *CompileError) Error() string { return e.Output }

// Outdated means that a program doesn't have the latest changes of some files.
type Outdated struct {
	Files   []string
	Program string
}

func (e *Outdated) Error() string {
	return fmt.Sprintf("%s was changed after %s was built; build it again first", e.Files[0], e.Program)
}

// Unfit is the part of a program that isn't built for hotcraft.
type Unfit struct {
	Of int // how many files were looked at

	// The compiler may have copied a function of these into its callers, or
	// worked out its result. A new version doesn't reach those places.
	Optimised []string
	Options   []string // such as -O2

	// The program doesn't say which static functions and variables are from
	// these files. On macOS, the debug information does.
	Lost []string
}

// unfit returns nil if there is no such file.
func unfit(units []*unit) *Unfit {
	o := &Unfit{}
	for _, u := range units {
		if !u.used {
			continue
		}
		o.Of++
		if opt := u.Optimised(); opt != "" {
			o.Optimised = append(o.Optimised, u.Source)
			if !slices.Contains(o.Options, opt) {
				o.Options = append(o.Options, opt)
			}
		} else if u.lost {
			o.Lost = append(o.Lost, u.Source)
		}
	}
	if len(o.Optimised)+len(o.Lost) == 0 {
		return nil
	}
	return o
}

// Unfit looks at the build that was started last.
func (s *Session) Unfit() *Unfit { return unfit(s.units) }

// build is a build of the program that hasn't been started.
type build struct {
	units  []*unit
	others []string
	unread unread
	prog   *link.Program
	disk   *disk

	foreign map[string]string
}

// Prepare gets ready to run a program.
func Prepare(db string, exe string, settings Settings) (*Session, error) {
	s := &Session{settings: settings}
	clean()
	var err error
	if s.tmp, err = os.MkdirTemp("", fmt.Sprintf("hotcraft-%d-", os.Getpid())); err != nil {
		return nil, err
	}
	if _, err := s.Read(db, exe); err != nil {
		s.Close()
		return nil, err
	}
	s.use()
	return s, nil
}

// Read gets ready to start a new build of the program. It compiles every
// source file as it is now, to compare saves with, and returns how many that
// were: results that still hold are used again. A running program isn't
// affected.
func (s *Session) Read(db string, exe string) (int, error) {
	s.next = nil
	d, err := openDisk(exe)
	if err != nil {
		return 0, err
	}
	im := d.image
	entries, missing, err := commands(db, im, s.settings.jobs())
	if err != nil {
		return 0, err
	}
	ignorePCH(entries)
	s.settings.change(entries)
	b := &build{unread: unread{files: missing}, prog: program(im), disk: d}
	built, err := os.Stat(exe)
	if err != nil {
		return 0, err
	}
	key := func(e compdb.Entry) string { return fmt.Sprintf("%q", e) }
	have := map[string]*unit{}
	for _, u := range s.units {
		have[key(u.Entry)] = u
	}
	var stale []*unit
	in, others := members(entries, im)
	if len(in) == 0 {
		return 0, fmt.Errorf("%s wasn't built from any of the files in compile_commands.json", exe)
	}
	var more []string
	b.foreign, more, err = foreign(db, im)
	if err != nil {
		return 0, err
	}
	b.others = slices.DeleteFunc(append(others, more...), s.ignored)
	unsure := map[*unit]string{}
	for _, m := range in {
		u := have[key(m.Entry)]
		delete(have, key(m.Entry))
		if u == nil {
			u = &unit{Entry: m.Entry}
		}
		u.objects = m.objects
		b.units = append(b.units, u)
		if !u.current() {
			stale = append(stale, u)
		}
		if m.unsure != "" {
			unsure[u] = m.unsure
			continue
		}
		b.disk.locals[u] = m.locals
		locals(b.prog, im, u.Source, m.locals)
	}
	if _, errs := s.compile(stale); errors.Join(errs...) != nil {
		return 0, errors.Join(errs...)
	}
	d.watch(b, s.ignored)
	late := s.leftOut(db, missing)
	check := func(files []string, than time.Time) {
		for _, d := range files {
			if fi, err := os.Stat(d); err == nil && fi.ModTime().After(than) && !slices.Contains(late, d) {
				late = append(late, d)
			}
		}
	}
	check(missing, built.ModTime())
	for _, u := range b.units {
		check(u.files(), built.ModTime())
		if fi, err := os.Stat(u.Product); err == nil {
			check(u.files(), fi.ModTime())
		}
		if why := unsure[u]; why != "" {
			b.prog.Unsure[u.Source] = &link.Unsure{Why: why, File: u.last.file}
			u.used, u.lost = false, false
			continue
		}
		b.prog.Baseline(u.Source, u.last.file)
		b.disk.objects[u] = u.last.file
		u.used = slices.ContainsFunc(u.last.file.Atoms, func(a *obj.Atom) bool {
			return a.Kind == obj.Text && slices.ContainsFunc(a.Names, func(n *obj.Sym) bool {
				if n.Global {
					return !n.Weak && b.prog.Globals[n.Name] != nil // any file can have the weak ones
				}
				return b.prog.Locals[u.Source][n.Name] != nil
			})
		})
		u.lost = u.used && b.disk.locals[u] == nil && slices.ContainsFunc(u.last.file.Atoms, func(a *obj.Atom) bool {
			return a.Name() != "" && !a.Names[0].Global && (a.Kind == obj.Data || a.Kind == obj.BSS || a.Kind == obj.Text && !obj.IsStartup(a.Name()))
		})
		b.prog.Partial[u.Source] = u.lost || u.Optimised() != ""
	}
	if len(late) > 0 {
		return 0, &Outdated{late, exe}
	}
	s.next = b
	return len(stale), nil
}

// program describes a program that wasn't patched. Addresses are as linked.
func program(im *image.Image) *link.Program {
	p := &link.Program{Globals: map[string]*link.Known{}, Locals: map[string]map[string]*link.Known{}, Objects: map[string]*obj.File{}, Partial: map[string]bool{}, Unsure: map[string]*link.Unsure{}, ExecStack: im.ExecStack, JumpSize: 4}
	if runtime.GOARCH == "amd64" {
		p.JumpSize = 5
	}
	for n, y := range im.Globals {
		p.Globals[n] = known(im, y)
	}
	return p
}

func known(im *image.Image, y image.Sym) *link.Known {
	if y.TLS {
		return &link.Known{Addr: y.Addr + uint64(im.TPOff), TLS: true}
	}
	return &link.Known{Addr: y.Addr, Size: y.Size, Picks: y.Picks, Also: y.Also}
}

// locals adds the unexported symbols of a source.
func locals(p *link.Program, im *image.Image, source string, syms map[string]image.Sym) {
	t := map[string]*link.Known{}
	for n, y := range syms {
		if im.Globals[n].Addr != y.Addr {
			t[n] = known(im, y)
		}
	}
	p.Locals[source] = t
}

// Refresh starts to compile what changed since it was last compiled, to save
// Read the time. Nothing else may be done with the session until the returned
// function has returned.
func (s *Session) Refresh() (wait func()) {
	var stale []*unit
	for _, u := range s.units {
		if !u.current() {
			stale = append(stale, u)
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.compile(stale) // Read finds the mistakes again
	}()
	return func() { <-done }
}

// Saved returns the files that changed after a time, without those made in the build folder.
func (s *Session) Saved(after time.Time) []string {
	var out []string
	add := func(f string) {
		if fi, err := os.Stat(f); err == nil && fi.ModTime().After(after) && !slices.Contains(out, f) && !s.ignored(f) {
			out = append(out, f)
		}
	}
	for _, u := range s.units {
		under := func(f string) bool { return strings.HasPrefix(f, u.Dir+string(filepath.Separator)) }
		for _, f := range u.files() {
			if !under(f) || under(u.Source) {
				add(f)
			}
		}
	}
	for _, f := range slices.Concat(s.unread.files, slices.Sorted(maps.Keys(s.foreign)), s.Inputs) {
		add(f)
	}
	return out
}

// Discard deletes what the project's own build made from these files, so that
// it makes it again. Many build tools only look whether an object file is
// newer than its source. It is, but without the change, if the source was saved
// during its compile. And make on macOS doesn't see a save in the same second.
func (s *Session) Discard(files []string) {
	for _, u := range s.units {
		if slices.ContainsFunc(u.files(), func(f string) bool { return slices.Contains(files, f) }) {
			for _, o := range u.objects {
				os.Remove(o)
			}
		}
	}
}

// use makes the build that was read the current one.
func (s *Session) use() {
	gone := s.units
	n := s.next
	s.units, s.others, s.unread, s.foreign, s.prog, s.disk, s.next, s.replaced, s.patched = n.units, n.others, n.unread, n.foreign, n.prog, n.disk, nil, nil, nil
	for _, u := range s.units {
		u.types, u.pending, u.with = u.last.types, false, nil
	}
	for _, u := range gone {
		if !slices.Contains(s.units, u) {
			s.drop(u)
		}
	}
}

func (u *unit) files() []string { return append([]string{u.Source}, u.deps...) }

// version tells two contents of a file apart.
type version struct{ size, changed int64 }

func versions(files []string) map[string]version {
	out := map[string]version{}
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil {
			out[f] = version{fi.Size(), fi.ModTime().UnixNano()}
		} else {
			out[f] = version{}
		}
	}
	return out
}

// current reports whether the latest result is what a compile would give now.
func (u *unit) current() bool {
	return u.made != nil && maps.Equal(u.made, versions(slices.Collect(maps.Keys(u.made))))
}

// clean removes what earlier runs left behind when they were killed.
func clean() {
	dirs, _ := filepath.Glob(filepath.Join(os.TempDir(), "hotcraft-*-*"))
	for _, d := range dirs {
		var pid, n int
		if _, err := fmt.Sscanf(filepath.Base(d), "hotcraft-%d-%d", &pid, &n); err == nil && syscall.Kill(pid, 0) == syscall.ESRCH {
			os.RemoveAll(d)
		}
	}
}

// Redirect makes old functions jump to new code. It returns how long the
// program stood still.
func (s *Session) Redirect(pairs [][2]uint64) (time.Duration, error) {
	if err := s.unwatch(); err != nil {
		return 0, err
	}
	return s.Conn.Redirect(pairs, s.prog.JumpSize, s.pauser, &s.fallback, nil)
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
	if s.faster.stop != nil {
		s.faster.stop()
		s.faster.wg.Wait()
	}
	s.disconnect()
	os.RemoveAll(s.tmp)
}

func (s *Session) disconnect() {
	if s.pauser != nil {
		s.pauser.Close()
	}
	if s.Conn != nil {
		s.Conn.Close()
	}
	if s.sock != nil {
		s.sock.Close()
	}
	s.pauser, s.Conn, s.sock, s.fallback, s.hooks, s.calls, s.early, s.stopped = nil, nil, nil, "", hooks{}, calls{}, nil, nil
}

// ErrEnded means that the program ended before hotcraft could connect to it.
// Done has the reason.
var ErrEnded = errors.New("the program ended at once")

// Start runs the program with the agent preloaded: the build read last, if it
// hasn't been started. The one before must have ended. If Start fails, the
// program isn't running. ErrEnded means that it ran and ended at once.
func (s *Session) Start(args []string) error {
	s.disconnect()
	if s.next != nil {
		s.use()
	}
	if err := s.launch(args, false); err != nil {
		return err
	}
	s.speedUpAll()
	return nil
}

// launch runs the program and connects to it. If held is true, it waits
// before its own code runs.
func (s *Session) launch(args []string, held bool) error {
	lib, err := agent.Library()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(s.tmp, "s")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "s")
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
	if held {
		s.Cmd.Env = append(s.Cmd.Env, "HOTCRAFT_HOLD=1")
	}
	if err := s.Cmd.Start(); err != nil {
		return err
	}
	// Its end also ends the wait for the agent.
	cmd, sock := s.Cmd, s.sock
	s.Done = make(chan error, 1)
	ended := make(chan struct{})
	go func() {
		err := pause.Wait(cmd)
		s.Done <- err
		close(ended)
		sock.Close()
	}()
	err = s.connect(10 * time.Second)
	if err == nil && !held {
		err = s.equip()
	}
	if err != nil {
		select {
		case <-ended:
			return ErrEnded
		case <-time.After(200 * time.Millisecond):
		}
		cmd.Process.Kill()
		<-ended
		return err
	}
	return nil
}

func (s *Session) speedUpAll() {
	if mode := os.Getenv("HOTCRAFT_FAST"); mode != "off" && s.faster.next == nil { // both are for tests
		s.startFaster()
		s.speedUpFirst(mode == "all")
	}
}

// Attach takes over the program that was read, which is running already. When
// the session is closed, it goes on with the code it has then.
func (s *Session) Attach(t *attach.Target) error {
	lib, err := agent.LateLibrary()
	if err != nil {
		return err
	}
	s.Done = make(chan error, 1)
	go func() {
		t.Wait()
		s.Done <- nil
	}()
	c, err := t.Load(lib)
	if err != nil {
		return err
	}
	s.connected(c)
	if err := s.equip(); err != nil {
		return err
	}
	s.speedUpAll()
	return nil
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
	s.connected(c)
	return nil
}

func (s *Session) connected(c *agent.Conn) {
	s.Conn = c
	p := s.prog
	p.Lookup = c.Dlsym
	p.Page = c.Page
	p.Code, p.CodeEnd = c.Pool, c.Pool+c.PoolSize/2
	p.DataAt, p.DataEnd = c.Pool+c.PoolSize/2, c.Pool+c.PoolSize
	slide := func(t map[string]*link.Known) {
		for _, k := range t {
			if !k.TLS {
				k.Addr += c.Slide
			}
		}
	}
	slide(p.Globals)
	for _, t := range p.Locals {
		slide(t)
	}
	p.DataEnd -= hookRoom
}

// equip prepares for hooks and for pausing the program's threads.
func (s *Session) equip() error {
	if err := s.arm(); err != nil {
		return err
	}
	if runtime.GOOS != "linux" {
		return nil
	}
	tid, err := s.Conn.Thread()
	if err != nil {
		return err
	}
	if os.Getenv("HOTCRAFT_PAUSE") == "signals" { // for tests
		s.fallback = "HOTCRAFT_PAUSE=signals"
	} else if s.pauser = pause.New(int(s.Conn.PID), tid); s.pauser == nil {
		s.fallback = "this kernel has no pidfd_open"
	}
	return nil
}

type compiled struct {
	file   *obj.File
	types  layout.Types
	places map[string]layout.Place // of its functions, by symbol
	deps   []string
	fast   bool
	debug  []byte // the whole object file, if it may be patched in
}

// compile returns the results and errors of the units.
func (s *Session) compile(units []*unit) ([]compiled, []error) {
	out := make([]compiled, len(units))
	errs := make([]error, len(units))
	sem := make(chan struct{}, s.settings.jobs())
	var wg sync.WaitGroup
	for i, u := range units {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i], errs[i] = s.compileOne(u)
		}()
	}
	wg.Wait()
	return out, errs
}

func (s *Session) compileOne(u *unit) (c compiled, err error) {
	if u.pending && u.current() {
		return u.last, nil
	}
	began, before := time.Now(), versions(u.files())
	u.made = nil
	defer func() {
		u.judge(err)
		if err != nil {
			return
		}
		u.deps, u.last = c.deps, c
		made := versions(u.files())
		for f, v := range made {
			// A header that is new here must be older than the compile.
			if was, ok := before[f]; ok && was != v || !ok && v.changed > began.Add(-50*time.Millisecond).UnixNano() {
				return
			}
		}
		u.made = made
	}()
	if f, src := s.usable(u); f != nil {
		if c, err = s.compileWith(context.Background(), u, f, src); err == nil {
			return c, nil
		}
		// Most likely a mistake in the source, and the normal compile fails
		// too. If it doesn't, the fast one isn't good for this file.
		defer func() {
			if err == nil {
				s.forget(u, f)
			}
		}()
	}
	return s.compileWith(context.Background(), u, nil, "")
}

// compileWith compiles a unit, the fast way if f isn't nil. src is the source
// then.
func (s *Session) compileWith(ctx context.Context, u *unit, f *fast, src string) (c compiled, err error) {
	dir, err := os.MkdirTemp(s.tmp, "o")
	if err != nil {
		return c, err
	}
	defer os.RemoveAll(dir)
	o, deps := filepath.Join(dir, "a.o"), filepath.Join(dir, "a.d")
	args := u.Command(o, deps)
	if f != nil {
		rest := filepath.Join(dir, filepath.Base(u.Source))
		if err := os.WriteFile(rest, []byte(u.Rest(src, f.preamble)), 0o600); err != nil {
			return c, err
		}
		args = u.CommandWith(f.header, rest, o, deps, f.clang)
	}
	if _, err := s.exec(ctx, u.Dir, args); err != nil {
		return c, err
	}
	c.deps = s.deps(deps, u)
	var wg sync.WaitGroup
	var terr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		c.types, terr = layout.Read(o)
	}()
	go func() {
		defer wg.Done()
		c.places, _ = layout.Places(o) // without them, only "what ran?" has less to say
	}()
	c.file, err = obj.Open(o)
	wg.Wait()
	if u.types != nil {
		c.debug, _ = os.ReadFile(o)
	}
	if err = errors.Join(err, terr); err == nil && f != nil {
		c.fast = true
		c.file.Equate(f.pairs)
		for n, l := range f.missing {
			if _, ok := c.types[n]; !ok {
				c.types[n] = l
			}
		}
		for _, d := range f.deps {
			if !slices.Contains(c.deps, d) {
				c.deps = append(c.deps, d)
			}
		}
	}
	return c, err
}

// deps reads a header list, without hotcraft's own files.
func (s *Session) deps(path string, u *unit) []string {
	deps := slices.DeleteFunc(compdb.Deps(path, u.Dir), func(d string) bool { return strings.HasPrefix(d, s.tmp+"/") })
	return append(u.Watch(deps), u.Binaries()...)
}

// Files lists the files whose change matters.
func (s *Session) Files() []string {
	seen := map[string]bool{}
	var out []string
	add := func(files []string) {
		for _, d := range files {
			if !seen[d] {
				seen[d] = true
				if !s.ignored(d) {
					out = append(out, d)
				}
			}
		}
	}
	add(slices.Sorted(maps.Keys(s.foreign)))
	add(s.all.of(s.units))
	add(s.unread.files)
	return append(out, s.Inputs...)
}

// Dir is the session's folder. Only the user can enter it.
func (s *Session) Dir() string { return s.tmp }

// Others lists the sources that are built for other programs only.
func (s *Session) Others() []string { return s.others }

// ErrStale means a source changed while it was compiled. Nothing was done.
var ErrStale = errors.New("a source changed during the compile")

// Patch brings the program up to date with the changed files. If current is
// given, it reports whether they are still as they were before the call.
//
// Changes that didn't get into the program are tried again with the next
// save: another file of the same save may have had a mistake.
func (s *Session) Patch(files map[string]bool, current func() bool) (res *Result, err error) {
	t0 := time.Now()
	var units []*unit
	hit := map[*unit]bool{}
	for _, u := range s.units {
		hit[u] = slices.ContainsFunc(u.files(), func(f string) bool { return files[f] })
	}
	s.regroup(hit)
	for _, u := range s.units {
		if hit[u] || u.pending {
			units = append(units, u)
		}
	}
	defer func() {
		if !errors.Is(err, ErrWaiting) {
			s.release()
		}
	}()
	objs, errs := s.compile(units)
	if current != nil && !current() {
		return nil, ErrStale
	}
	s.unread.saved(files, s.units)
	var mistakes []error
	for i, u := range units {
		if errs[i] != nil && hit[u] {
			mistakes = append(mistakes, errs[i])
		}
	}
	if len(mistakes) > 0 {
		for _, u := range units {
			u.pending = true
		}
		return nil, errors.Join(mistakes...)
	}
	// A mistake in a file that this save didn't touch was reported before.
	var broken []error
	for i := len(units) - 1; i >= 0; i-- {
		if errs[i] != nil {
			if units[i].used {
				broken = append(broken, errs[i])
			}
			units, objs = slices.Delete(units, i, i+1), slices.Delete(objs, i, i+1)
		}
	}
	var carried carry
	var first []string
	defer func() {
		// A carried layout must reach every file that uses it, or none.
		keep := s.Rebuilds || len(carried.names) > 0 || errors.Is(err, ErrWaiting)
		for _, u := range units {
			u.pending = err != nil && keep
		}
		s.together(units, err)
	}()
	res = &Result{Compile: time.Since(t0)}
	for i, u := range units {
		u.edited = u.edited || files[u.Source]
		if objs[i].fast {
			res.Fast++
		} else if u.edited {
			defer s.speedUp(u)
		}
	}
	res.Sources = len(units)
	t0 = time.Now()
	carried, first = s.carry(units, objs)
	if len(carried.names) > 0 && len(broken) > 0 {
		return nil, errors.Join(broken...)
	}
	reasons := append(slices.Clone(s.unread.changes), s.refused(files)...)
	var changes []link.Change
	for i, u := range units {
		var recast []string
		for _, n := range layout.Changed(u.types, objs[i].types) {
			if carried.types[n] {
				continue
			}
			if v, ok := strings.CutPrefix(n, "function "); ok {
				if runtime.GOOS == "darwin" {
					v = "_" + v
				}
				recast = append(recast, v)
				continue
			}
			r := "the layout of " + n + " changed"
			if v, ok := strings.CutPrefix(n, "variable "); ok {
				r = "the type of " + v + " changed"
			} else if v, ok := strings.CutPrefix(n, "kind of "); ok {
				r = v + " got or lost a destructor or copy constructor, which changes how functions pass its objects"
			} else if v, ok := strings.CutPrefix(n, "enum of "); ok {
				r = "the values of the enum of " + v + " changed"
			} else if v, ok := strings.CutPrefix(n, "enum "); ok {
				r = "the values of enum " + v + " changed, and the program has variables of it"
			} else if v, ok := strings.CutPrefix(n, "lambda "); ok {
				if runtime.GOOS == "darwin" && strings.HasPrefix(v, "_Z") {
					v = "_" + v // c++filt expects the symbol, not the C++ name
				}
				r = "the captures of a lambda changed: " + v
			}
			reasons = append(reasons, r)
		}
		changes = append(changes, link.Change{Source: u.Source, New: objs[i].file, Carry: len(carried.types) > 0, Fresh: carried.fresh[u], Keep: hooksOf(u, objs[i].file), Recast: recast})
	}
	if len(reasons)+len(first) > 0 {
		// A changed type also changes the variables and lambdas that hold it.
		slices.Sort(reasons)
		reasons = slices.Compact(reasons)
		isLayout := func(r string) bool { return strings.HasPrefix(r, "the layout of ") }
		if slices.ContainsFunc(reasons, isLayout) {
			reasons = slices.DeleteFunc(reasons, func(r string) bool { return !isLayout(r) })
		}
		return nil, &link.Restart{Reasons: demangle(append(first, reasons...))}
	}
	p, err := s.prog.Link(changes)
	if err != nil {
		var re *link.Restart
		if errors.As(err, &re) {
			re.Reasons = demangle(re.Reasons)
		}
		return nil, err
	}
	if held, err := s.holders(p.Moved); err != nil {
		return nil, err
	} else if len(held) > 0 {
		return nil, &link.Restart{Reasons: demangle(held)}
	}
	if len(p.Redirects) > 0 {
		if err := errors.Join(s.unwatch(), s.loops(p.Redirects)); err != nil {
			return nil, err
		}
	}
	res.Link = time.Since(t0)
	about := about{functions: demangle(p.Names()), types: carried.names}
	hooked := len(p.Redirects) > 0 || len(carried.names) > 0
	was, err := s.live()
	if err != nil {
		return nil, err
	}
	if hooked {
		if err := s.wait(); err != nil {
			return nil, err
		}
		if about.old, err = s.oldCode(p, carried); err != nil {
			return nil, err
		}
		if err := s.runHooks(before, was, about, false); err != nil {
			return nil, err
		}
	}
	if err := s.load(p, res, about.old); err != nil {
		if hooked {
			err = errors.Join(err, s.runHooks(after, was, about, true))
		}
		return nil, err
	}
	p.Commit()
	if err := s.arm(); err != nil {
		return nil, err
	}
	is, err := s.live()
	if err != nil {
		return nil, err
	}
	res.Notes = append(changedHooks(was, is), carried.notes...)
	if hooked {
		err := s.runHooks(after, is, about, false)
		if errors.As(err, new(*HookEnded)) {
			return nil, err
		} else if err != nil {
			res.Notes = append(res.Notes, err.Error())
		}
	}
	for i, u := range units {
		was := maps.Clone(u.types)
		maps.DeleteFunc(was, func(n, _ string) bool { return carried.types[n] })
		u.types, u.debug = layout.After(was, objs[i].types), objs[i].debug
	}
	res.Patched, res.Added, res.Kept = about.functions, demangle(p.Added), demangle(p.Kept)
	res.Unfit = unfit(units)
	s.note(p, res.Patched, units, objs)
	return res, nil
}

// load writes a patch into the program and lets the old functions jump to it.
func (s *Session) load(p *link.Patch, res *Result, old *oldCode) (err error) {
	t0 := time.Now()
	defer func() { res.Load = time.Since(t0) }()
	if len(p.Data) > 0 {
		if err := s.Conn.Write(p.DataAddr, p.Data, false); err != nil {
			return err
		}
	}
	if len(p.Code) > 0 {
		if err := s.Conn.Write(p.CodeAddr, p.Code, true); err != nil {
			return err
		}
	}
	p.Spend()
	if p.Unwind != 0 {
		if err := s.Conn.RegisterUnwind(p.Unwind, p.UnwindLen, p.CodeAddr); err != nil {
			return err
		}
	}
	if len(p.Redirects) == 0 {
		return nil
	}
	pairs := make([][2]uint64, len(p.Redirects))
	for i, r := range p.Redirects {
		pairs[i] = [2]uint64{r.At, r.To}
	}
	res.Jumps = pairs
	if old != nil {
		res.Stopped, err = s.redirectWithout(pairs, old)
	} else {
		res.Stopped, err = s.Redirect(pairs)
	}
	if err != nil {
		return err
	}
	res.Signals = s.fallback
	if before, err := s.Conn.CrashedBefore(); err == nil {
		for _, c := range before {
			s.early = append(s.early, s.describe(c))
		}
	}
	if s.replaced == nil {
		s.replaced = map[uint64]*replaced{}
	}
	for _, r := range p.Redirects {
		f := s.replaced[r.At]
		if f == nil {
			f = &replaced{name: r.Name, source: r.Source, live: span{r.At + s.prog.JumpSize, r.At + r.Size}}
			s.replaced[r.At] = f
		}
		f.old = append(f.old, f.live)
		f.live, f.to = span{r.Body, r.Body + r.ToSize}, r.To
		res.funcs = append(res.funcs, r.At)
	}
	return nil
}

// loops refuses to replace a function that has a loop at its very start. A call
// that is still in it would go back into the middle of the jump written there.
func (s *Session) loops(rs []link.Redirect) error {
	var names []string
	for _, r := range rs {
		if s.replaced[r.At] != nil || s.prog.JumpSize == 4 {
			continue
		}
		code, err := s.Conn.Read(r.At, r.Size)
		if err != nil {
			return err
		}
		if entry.Loops(runtime.GOARCH, code) {
			names = append(names, r.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	names = demangle(names)
	for i, n := range names {
		names[i] = n + " has a loop at its very start, and a call that is still in it would crash"
	}
	return &link.Restart{Reasons: names}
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
