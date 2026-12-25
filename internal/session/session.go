// Package session runs a program and patches it as its sources change. When
// that isn't possible, it can take over a new build of the program.
package session

import (
	"cmp"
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
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/pause"
	"github.com/hamdiwanis/hotcraft/internal/record"
)

type unit struct {
	compdb.Entry
	key    string // tells entries apart
	lib    bool   // only libraries have it, not the program itself
	deps   []string
	used   bool // the program has functions of it
	lost   bool // but its unexported ones and its static variables can't be found
	edited bool // worth a faster compile: saved before, or likely to be

	objects []string // what the project's own build makes from it

	last    compiled           // the latest result
	made    map[string]version // the files it was made from, or nil if they were changing
	pending bool               // the program lacks a change in it
	waiting bool               // that uses something the program doesn't have yet; other saves don't wait for it
	with    []*unit            // what was refused together with it last
	past    []compiled         // results, the latest last
	gap     map[string]version // of the first one that was thrown away

	keep      string        // where the latest object file is, for debuggers, or ""
	optimised *compdb.Entry // how the program was built, while the unit runs without optimisation

	like string // the source whose command it was given, if it has none of its own
	news bool   // the command is new
}

type Session struct {
	Cmd  *exec.Cmd // nil if the program ran before
	Conn *agent.Conn
	Done chan error // gets what waiting for the program returned

	// Rebuilds means that a refused change is not dropped: the caller builds
	// the program, or tries again with the next save.
	Rebuilds bool

	pauser   pause.Pauser // nil if the agent stops the threads
	fallback string       // why it isn't used, once known

	units   []*unit
	entries []compdb.Entry
	others  []string // sources that aren't part of the program
	unread  unread   // sources that hotcraft can't compile
	exe     *module
	libs    []*module // those that have a part of the units
	next    *build
	tmp     string
	sock    net.Listener

	built *link.Program // exe's before the program started
	file  version       // the program's

	foreign  map[string]string    // the program's files that can't be patched, and why
	replaced map[uint64]*replaced // by the address of the program's own copy
	calls    calls
	objects  []object      // what debuggers know
	news     []*link.Patch // what they don't know yet
	gates    gates
	quieted  bool       // threads are stopped with a signal that debuggers ignore
	starting []starting // new globals that aren't set up yet

	hooks  hooks
	around around

	loaded  []agent.Loaded          // all that the program has loaded, in that order
	images  map[uint64]*module      // the same by number; nil if hotcraft leaves it alone
	strange map[uint64]*image.Image // those that it leaves alone, once elsewhere has read them
	pools   []pool                  // of libraries that were closed
	held    bool                    // the program waits when it loads a library
	joined  bool                    // the program was running before

	faster faster
	Notice func(string) // told about faster compiles; may be called at any time
}

// replaced is a function with old copies. A thread may still be in one.
type replaced struct {
	name string
	old  []span
	live span
	to   uint64 // where its first bytes jump to
}

type span struct{ from, to uint64 }

func (f *replaced) use(now span) {
	f.old = append(slices.DeleteFunc(f.old, func(o span) bool { return o == now }), f.live)
	f.live = now
}

// Result says what a save did.
type Result struct {
	Patched []string // demangled
	Added   []string
	Fresh   []string // new variables that needed code to set them up
	Kept    []string // variables that keep their value although their initial value changed
	Stay    []string // functions that Deoptimize had to leave as they are
	Compile time.Duration
	Sources int // how many were compiled
	Fast    int // how many of them with precompiled headers
	Link    time.Duration
	Load    time.Duration
	Stopped time.Duration // how long the program stood still
	Jumps   [][2]uint64   // old function and new code
	Signals string        // why threads were paused with signals, if they were
	Notes   []string      // about hooks and changed types
	funcs   []uint64

	Libraries []string // that something was patched in
	Away      []string // saved sources of libraries that the program hasn't loaded

	New     []NewFile // files that the program had nothing of until now
	Moved   []link.Move
	Idle    []string // new or changed functions that nothing in the program uses
	Unused  []string // files that were compiled, but that the program has nothing of
	Rivals  []link.Rival
	Listed  []string // files that are new in the list of commands, and not used
	Dropped []string // files that aren't in it anymore, but in the program
	Options []string // why it needs a restart, with other compiler options in the list

	broken  error    // mistakes in other files than the saved ones
	reasons []string // why the saved files can't be patched, whatever changed
	carried bool     // a type changed that the program carries over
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

	Optimised []string
	Options   []string // such as -O2

	// The program doesn't say which static functions and variables are from
	// these files. On macOS, the debug information does.
	Lost []string
}

// Unfit looks at the build that was started last. It returns nil if all of it
// is fit.
func (s *Session) Unfit() *Unfit {
	o := &Unfit{}
	for _, u := range s.units {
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

// build is a build of the program that hasn't been started.
type build struct {
	units   []*unit
	entries []compdb.Entry
	others  []string
	unread  unread
	exe     *module
	file    version

	foreign map[string]string

	db     string
	read   version // of db
	listed map[string][]compdb.Entry
}

// Prepare gets ready to run a program.
func Prepare(db string, exe string) (*Session, error) {
	s := &Session{}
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
	im, bare := image.Open(exe)
	if bare != nil {
		if im = image.Stripped(exe); im == nil {
			return 0, bare
		}
	}
	var libs []*image.Image
	for _, path := range libraries(db, exe) {
		if lib := openLibrary(path); lib != nil {
			libs = append(libs, lib)
		}
	}
	list := db
	if !record.Is(db) {
		list = compdb.Path(db)
	}
	b := &build{db: list, read: at(list), exe: newModule(exe, im)}
	entries, unknown, err := commands(db, im, libs)
	if err != nil {
		return 0, err
	}
	b.unread, b.listed = unread{files: unknown}, bySource(entries)
	if there := slices.DeleteFunc(slices.Clone(entries), func(e compdb.Entry) bool { return missing(e.Source) }); len(there) > 0 {
		entries = there // the list may be older than the build
	}
	entries = append(entries, s.unlisted(b, im)...)
	b.entries = entries
	b.exe.prog.TLSBase, b.exe.prog.Lasting = uint64(im.TPOff), true
	b.exe.prog.Globals = b.exe.known(im.Globals)
	built, err := os.Stat(exe)
	if err != nil {
		return 0, err
	}
	b.exe.built = built.ModTime()
	in, others := members(entries, im)
	if bare != nil {
		in, others = inLibrary(entries, im), nil
	}
	have := map[string]*unit{}
	for _, u := range s.units {
		have[u.key] = u
	}
	take := func(in []*member) {
		for _, m := range in {
			if m.take(have); !slices.Contains(b.units, m.of) {
				b.units = append(b.units, m.of)
			}
		}
	}
	take(in)
	own := len(b.units)
	for _, lib := range libs {
		take(inLibrary(entries, lib))
	}
	for i, u := range b.units {
		u.lib = i >= own
	}
	if len(b.units) == 0 && bare != nil {
		return 0, bare
	} else if len(b.units) == 0 {
		return 0, fmt.Errorf("%s wasn't built from any of the files in compile_commands.json", exe)
	}
	stale := slices.DeleteFunc(slices.Clone(b.units), (*unit).current)
	_, errs := s.compile(stale)
	for i, u := range stale {
		if errs[i] == nil {
			continue
		}
		if at := slices.Index(b.units, u); at < own {
			return 0, errors.Join(errs...)
		} else {
			b.units = slices.Delete(b.units, at, at+1)
		}
	}
	var more []string
	if b.foreign, more, err = foreign(db, append(libs, im)); err != nil {
		return 0, err
	}
	b.others = append(slices.DeleteFunc(others, func(f string) bool {
		return slices.ContainsFunc(b.units, func(u *unit) bool { return u.Source == f })
	}), more...)
	s.fill(b.exe, in, func(u *unit) (compiled, string) { return u.last, "" })
	mark(b.units, []*module{b.exe})
	for _, m := range s.libs {
		if fi, err := os.Stat(m.path); err == nil {
			m.built = fi.ModTime()
		}
	}
	old := &Outdated{}
	add := func(program string, files []string) {
		for _, f := range files {
			if old.Program = cmp.Or(old.Program, program); !slices.Contains(old.Files, f) {
				old.Files = append(old.Files, f)
			}
		}
	}
	add(exe, s.leftOut(db, unknown))
	add(exe, newer(unknown, built.ModTime()))
	for _, m := range append([]*module{b.exe}, s.libs...) {
		add(m.path, m.late())
	}
	if len(old.Files) > 0 {
		return 0, old
	}
	b.file = version{built.Size(), built.ModTime().UnixNano()}
	s.next = b
	return len(stale), nil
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
		if fi, err := os.Stat(f); err == nil && fi.ModTime().After(after) && !slices.Contains(out, f) {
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
	for _, f := range s.unread.files {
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
	s.around.settle(s.next)
	s.units, s.entries, s.others, s.unread, s.foreign, s.exe = s.next.units, s.next.entries, s.next.others, s.next.unread, s.next.foreign, s.next.exe
	s.built, s.file, s.next = s.exe.prog, s.next.file, nil
	for _, u := range s.units {
		u.pending, u.waiting, u.news, u.with = false, false, false, nil
	}
	for _, u := range gone {
		if !slices.Contains(s.units, u) {
			s.drop(u)
		}
	}
	s.survey()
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
	return s.jump(pairs, nil, nil)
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
		at, err = s.pauser.Stacks(s.text())
	}
	if err != nil {
		return nil // it only costs a hint
	}
	if at != nil {
		s.undescribe(at)
		s.settle()
	}
	var out []string
	for _, f := range r.funcs {
		if f := s.replaced[f]; f != nil && slices.ContainsFunc(at, func(pc uint64) bool {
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
	s.pauser, s.Conn, s.sock, s.fallback, s.hooks, s.calls = nil, nil, nil, "", hooks{}, calls{}
	s.libs, s.loaded, s.images, s.strange, s.pools, s.starting, s.held, s.joined = nil, nil, nil, nil, nil, nil, false, false
}

// ErrEnded means that the program ended before hotcraft could connect to it.
// Done has the reason.
var ErrEnded = errors.New("the program ended at once")

// Start runs the program with the agent preloaded: the build read last. If that
// was started before, it starts again as it was built, without the patches. The
// one before must have ended. If Start fails, the program isn't running.
// ErrEnded means that it ran and ended at once.
func (s *Session) Start(args []string) error {
	s.disconnect()
	if s.next != nil {
		s.use()
	}
	s.unpatch()
	lib, err := agent.Library()
	if err != nil {
		return err
	}
	path := filepath.Join(s.tmp, "s")
	os.Remove(path)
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
	if err := s.connect(10 * time.Second); err != nil {
		select {
		case <-ended:
			return ErrEnded
		case <-time.After(200 * time.Millisecond):
		}
		cmd.Process.Kill()
		<-ended
		return err
	}
	s.speedUpAll()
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
	s.unpatch()
	lib, err := agent.Library()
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
	s.joined = true
	if err := s.connected(c); err != nil {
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
	return s.connected(c)
}

func (s *Session) connected(c *agent.Conn) error {
	s.Conn, s.objects, s.news, s.gates, s.quieted = c, nil, nil, gates{}, false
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
	p := s.exe.prog
	p.Lookup = func(name string) (uint64, error) {
		if at := s.descriptor(name); at != 0 {
			return at, nil
		}
		return c.Dlsym(name)
	}
	p.Thread = func(name string) (uint64, uint64, error) { return s.thread(s.exe, name) }
	p.Another = func(name string, gone bool) (string, error) { return s.another(s.exe, name, gone) }
	if p.JumpSize == 5 {
		c.PoolSize /= 2
		s.gates.regions = []uint64{c.Pool + c.PoolSize}
	}
	p.Page = c.Page
	p.Code, p.CodeEnd = c.Pool, c.Pool+c.PoolSize/2
	p.DataAt, p.DataEnd = c.Pool+c.PoolSize/2, c.Pool+c.PoolSize
	s.exe.slide(c.Slide)
	if err := s.steady(func() error { return nil }); err != nil {
		return err
	}
	for _, m := range s.libs {
		m.prog.Lasting = true
	}
	p.DataEnd -= hookRoom
	if err := s.arm(); err != nil && !errors.Is(err, agent.ErrClosed) {
		return err
	}
	return s.hold()
}

type compiled struct {
	file  *obj.File
	types layout.Types
	deps  []string
	fast  bool
	made  map[string]version // the files it was made from

	globals map[string]layout.Global // if one function sets them all up
}

// compile returns the results and errors of the units.
func (s *Session) compile(units []*unit) ([]compiled, []error) {
	out := make([]compiled, len(units))
	errs := make([]error, len(units))
	sem := make(chan struct{}, max(1, runtime.NumCPU()-2))
	var wg sync.WaitGroup
	for i, u := range units {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if u.current() && (u.keep == "" || !missing(u.keep)) {
				out[i] = u.last
				return
			}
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
		if err != nil {
			return
		}
		u.deps = c.deps
		defer func() { u.last = c }()
		made := versions(u.files())
		for f, v := range made {
			// A header that is new here must be older than the compile.
			if was, ok := before[f]; ok && was != v || !ok && v.changed > began.Add(-50*time.Millisecond).UnixNano() {
				return
			}
		}
		u.made = made
		c.made = made
		u.remember(c)
	}()
	if f, src := s.usable(u); f != nil {
		if c, err = s.compileWith(context.Background(), u, f, src, u.keep); err == nil {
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
	return s.compileWith(context.Background(), u, nil, "", u.keep)
}

// compileWith compiles a unit, the fast way if f isn't nil. src is the source
// then. The object file is moved to keep, or deleted if that is "".
func (s *Session) compileWith(ctx context.Context, u *unit, f *fast, src, keep string) (c compiled, err error) {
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
	var lambdas layout.Lambdas
	var places map[string]obj.Place
	wg.Add(2)
	go func() {
		defer wg.Done()
		c.types, lambdas, terr = layout.Read(o)
	}()
	go func() {
		defer wg.Done()
		places, _ = layout.Places(o) // without them, only "what ran?" has less to say
	}()
	if u.Optimised() != "" || u.optimised != nil {
		c.file, err = obj.OpenOptimised(o)
	} else {
		c.file, err = obj.Open(o)
	}
	wg.Wait()
	if err == nil && u.Optimised() == "" && c.file.Merged() {
		c.globals, err = layout.Globals(o)
	}
	if err == nil && keep != "" && os.Rename(o, keep) == nil {
		c.file.Path = keep
	} else if err == nil {
		c.file.Debug = nil
	}
	if err = errors.Join(err, terr); err == nil {
		c.file.Lambdas, c.file.Places = lambdas, places
	}
	if err == nil && f != nil {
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
	out := slices.Sorted(maps.Keys(s.foreign))
	add := func(files []string) {
		for _, d := range files {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	for _, u := range s.units {
		add(u.files())
	}
	add(s.unread.files)
	add(slices.Collect(maps.Keys(s.around.arrived)))
	return out
}

// Others lists the sources that are built for other programs only.
func (s *Session) Others() []string { return s.others }

// ErrStale means a source changed while it was compiled. Nothing was done.
var ErrStale = errors.New("a source changed during the compile")

// save does what Patch does for the units that the save hit, the pending ones
// and, if waiting is set, the waiting ones.
func (s *Session) save(files map[string]bool, hit map[*unit]bool, waiting bool, current func() bool) (res *Result, err error) {
	t0 := time.Now()
	units := []*unit{}
	for _, u := range s.units {
		if !hit[u] && !u.pending && !(u.waiting && waiting) {
			continue
		}
		if gone, sure := s.vanished(u); !gone {
			u.keep = s.object(u)
			units = append(units, u)
		} else if !sure {
			return nil, ErrStale
		}
	}
	was := make([]compiled, len(units))
	for i, u := range units {
		was[i] = u.last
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
	s.unread.saved(s.known(files), s.units)
	var mistakes []error
	for i, u := range units {
		if errs[i] != nil && (hit[u] || len(hit) == 0) {
			mistakes = append(mistakes, errs[i])
		}
	}
	if len(mistakes) > 0 && (len(hit) > 0 || len(mistakes) == len(units)) {
		for _, u := range units {
			u.pending = u.pending || !u.waiting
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
			units, objs, was = slices.Delete(units, i, i+1), slices.Delete(objs, i, i+1), slices.Delete(was, i, i+1)
		}
	}
	did := &Result{Compile: time.Since(t0), broken: errors.Join(broken...), reasons: append(slices.Clone(s.unread.changes), s.refused(files)...)}
	defer func() {
		if errors.Is(err, ErrStale) {
			return
		}
		// A carried layout must reach every file that uses it, or none.
		keep := s.Rebuilds || did.carried || errors.Is(err, ErrWaiting)
		var re *link.Restart
		for _, u := range units {
			u.pending = err != nil && keep
			u.waiting = errors.As(err, &re) && (len(re.Missing) > 0 || len(s.starting) > 0) && !keep
		}
		s.together(units, err)
	}()
	for i, u := range units {
		u.edited = u.edited || files[u.Source]
		if objs[i].fast {
			did.Fast++
		} else if u.edited {
			defer s.speedUp(u)
		}
	}
	did.Sources = len(units)
	if s.Debugged() {
		if _, err := s.plan(units, did); err != nil {
			return nil, err // before waiting for a program that is stopped
		}
	}
	if err := s.hold(); err != nil {
		return nil, err
	}
	if err := s.update(units, files, did); err != nil {
		return nil, err
	}
	did.Away = s.away(units, was, files, len(did.Patched) == 0)
	for _, u := range units {
		if files[u.Source] && !u.lib && !s.part(u) && !slices.ContainsFunc(did.Rivals, func(r link.Rival) bool { return r.Source == u.Source }) {
			did.Unused = append(did.Unused, u.Source)
		}
	}
	return did, nil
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
