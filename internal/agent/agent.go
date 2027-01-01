// Package agent talks to the library that hotcraft loads into the program.
package agent

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/child"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/pause"
	"github.com/hamdiwanis/hotcraft/internal/private"
)

//go:embed lib/agent.c
var agentC []byte

//go:embed lib/crash.c
var crashC []byte

var source = slices.Concat(agentC, crashC)

var le = binary.LittleEndian

func Library(ctx context.Context) (string, error) { return Compile(ctx, "agent", source) }

// LateLibrary is for a program that runs already, which has little room for
// another library's thread-locals.
func LateLibrary(ctx context.Context) (string, error) {
	return Compile(ctx, "agent", slices.Concat([]byte("#define LATE\n"), source))
}

var compiling sync.Mutex // several sessions may need the same library at once

// It is built with the user's own compiler the first time, and kept.
func Compile(ctx context.Context, name string, source []byte) (string, error) {
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	cache, err := private.Cache()
	if err != nil {
		return "", err
	}
	args := []string{"-std=gnu11", "-O1", "-x", "c", "-", "-shared", "-fPIC", "-pthread"}
	ext := ".so"
	if runtime.GOOS == "darwin" {
		ext = ".dylib" // -g would leave a .dSYM folder
	} else {
		args = append(args, "-g", "-ldl")
	}
	sum := sha256.Sum256(append([]byte(cc+runtime.GOARCH), source...))
	path := filepath.Join(cache, name+"-"+hex.EncodeToString(sum[:8])+ext)
	compiling.Lock()
	defer compiling.Unlock()
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	tmp := fmt.Sprintf("%s.%d", path, os.Getpid())
	defer os.Remove(tmp)
	command := []string{cc}
	if _, err := exec.LookPath(cc); err != nil && strings.TrimSpace(cc) != "" {
		command = strings.Fields(cc) // "ccache gcc"
	}
	compile := func(source []byte, more ...string) (string, error) {
		cmd := child.Alone(exec.Command(command[0], slices.Concat(command[1:], args, more, []string{"-o", tmp})...))
		cmd.Stdin = bytes.NewReader(source)
		return child.Output(ctx, cmd)
	}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" && bothArm(ctx, tmp, compile, source) {
		return path, os.Rename(tmp, path)
	}
	if out, err := compile(source); errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("there is no C compiler %q, which hcc needs once to build a small library; install gcc or clang (on a Mac: xcode-select --install), or name yours in CC", cc)
	} else if err != nil {
		return "", fmt.Errorf("compiling the %s with %s: %w\n%s", name, cc, err, out)
	}
	return path, os.Rename(tmp, path)
}

// bothArm adds an empty library for arm64e, which is what Apple's own programs are: without
// system integrity protection, one that the program starts ends if it can't load the agent.
func bothArm(ctx context.Context, tmp string, compile func([]byte, ...string) (string, error), source []byte) bool {
	parts := []string{tmp + ".arm64", tmp + ".arm64e"}
	for i, p := range parts {
		defer os.Remove(p)
		if i > 0 {
			source = nil
		}
		if _, err := compile(source, "-arch", strings.TrimPrefix(filepath.Ext(p), ".")); err != nil || os.Rename(tmp, p) != nil {
			return false
		}
	}
	_, err := child.Output(ctx, child.Alone(exec.Command("lipo", "-create", "-output", tmp, parts[0], parts[1])))
	return err == nil
}

// Temporary makes a folder for a session. The path of a socket has a limit.
func Temporary() (string, error) {
	dir, err := private.Temporary()
	if err != nil {
		return "", err
	}
	const longest = "/s1234567890/s"
	if n := len(syscall.RawSockaddrUnix{}.Path); len(dir)+len(longest) >= n {
		private.Remove(dir)
		return "", fmt.Errorf("the path of %s is too long for a socket in it; set TMPDIR to a shorter folder", filepath.Dir(dir))
	}
	return dir, nil
}

// Spaces and colons separate paths in the variable that preloads a library.
func Preload(lib, tmp string) (string, error) {
	separators := " :"
	if runtime.GOOS == "darwin" {
		separators = ":"
	}
	if !strings.ContainsAny(lib, separators) {
		return lib, nil
	}
	link := filepath.Join(tmp, filepath.Base(lib))
	if strings.ContainsAny(link, separators) {
		return "", fmt.Errorf("%s can't be loaded into a program because of the space or colon in its path; set TMPDIR to a folder without one", lib)
	}
	if err := os.Symlink(lib, link); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	return link, nil
}

type Hello struct {
	Slide, Exe           uint64
	FirstPool, FirstSize uint64 // memory for new code; more comes from NewPool
	Page, PID            uint64
	AtFrame              uint64 // what hotcraft_frame() has to call
	Root, Changes        uint64 // of a fork: the program's pid, and how many changes it has
	LastImage            uint64 // of a fork: up to this ID, its libraries are the program's
	FirstImages          uint64 // up to this ID, libraries were there before the agent, and stay
	NewestImage          uint64 // of a fork: if this is another ID than LastImage, it has libraries of its own
}

type Conn struct {
	c net.Conn
	Hello
	since     atomic.Int64          // when the unanswered request was made
	asked     atomic.Uint32         // which one that is
	hook      atomic.Int64          // how long the latest hook may take
	why       atomic.Pointer[error] // see Cut
	replies   chan answer
	over      chan struct{} // closed when nothing more is read
	loads     chan uint32
	Forks     *Forks                     // of the program, or nil
	family    *Forks                     // the program and its forks
	images    []Loaded                   // the latest list
	unwinders map[uint64]*image.Unwinder // by ID of a library, nil for one without
	latest    sync.Mutex                 // for sending to loads
	partly    atomic.Bool
	broken    atomic.Bool
	filters   int // that the program began with, for its system calls
	tid       int // of the agent's thread, or 0 if it hasn't said that

	mu      sync.Mutex
	crashes []*Crash // not asked for yet
}

var ErrRefused = errors.New("agent")

// Knock is what a process says that was started with the agent: which file it
// runs. The program knocks, but so does a script that starts it, and all else
// that the script runs.
type Knock struct {
	PID uint64
	File
}

// File tells one version of a file from all others.
type File struct{ Dev, Ino, Size, Changed uint64 }

func FileOf(f os.FileInfo) File {
	st := f.Sys().(*syscall.Stat_t)
	return File{uint64(st.Dev), st.Ino, uint64(f.Size()), uint64(f.ModTime().UnixNano())}
}

// ReadKnock reads what a process says that has just started, and finds out its
// process id as hcc sees it. The process waits for the answer then: Welcome, or
// a closed connection if it isn't the program. A fork of the program doesn't
// wait, and has more to say.
func ReadKnock(c *net.UnixConn) (k Knock, fork *Hello, pid int, err error) {
	c.SetDeadline(time.Now().Add(patience))
	_, b, err := (&Conn{c: c}).message(false)
	if err == nil && len(b) == binary.Size(Hello{}) {
		fork = &Hello{}
		err = decode(b, fork)
	} else if err == nil {
		err = decode(b, &k)
	}
	if err == nil {
		if pid = peer(c); pid == 0 {
			err = errors.New("unknown process")
		}
	}
	return k, fork, pid, err
}

// Welcome connects to the program that has knocked. If wait is true, its own
// code begins after Begun, or after a second or two (Linux). If pass is true, what
// it starts knocks too.
func Welcome(c *net.UnixConn, wait, pass bool) (*Conn, error) {
	c.SetDeadline(time.Now().Add(patience))
	defer c.SetDeadline(time.Time{})
	pid := peer(c)
	yes := byte(1)
	if wait {
		yes = 2
	}
	if pass {
		yes |= 4
	}
	if _, err := c.Write([]byte{yes}); err != nil {
		c.Close()
		return nil, err
	}
	a, err := greet(listen(c, false))
	if err == nil && a.PID != uint64(pid) { // hcc would look into another process
		return nil, a.damaged()
	}
	return a, err
}

// Begun lets a program begin that waits for that.
func (a *Conn) Begun() error {
	_, err := a.request(opBegun, nil)
	return err
}

// patience is how long a process may take to answer when it starts.
const patience = 5 * time.Second

// Greet waits for the greeting of an agent that hcc attach loads. A program that
// can't load it says why instead, and closes the connection.
func Greet(c net.Conn) (*Conn, error) { return greet(listen(c, true)) }

func greet(a *Conn) (*Conn, error) {
	b, err := a.reply()
	if err == nil {
		err = decode(b, &a.Hello)
	}
	if err == nil && (a.Page < 4096 || a.Page > 65536 || a.Page&(a.Page-1) != 0 || a.FirstSize > 1<<30) {
		err = ErrDamaged
	}
	if err != nil {
		a.Close()
		return nil, err
	}
	a.filters = pause.Filters(int(a.PID), int(a.PID))
	go a.untilAlone()
	return a, nil
}

// untilAlone closes the connection when only the agent keeps the process from
// ending. The agent's thread ends then, and as the last one it ends the process.
func (a *Conn) untilAlone() {
	for !alone(int(a.PID)) {
		select {
		case <-a.over:
			return
		case <-time.After(time.Second):
		}
	}
	a.c.Close()
}

func listen(c net.Conn, attached bool) *Conn {
	a := &Conn{c: toEnd{c}, over: make(chan struct{}), replies: make(chan answer, 1), loads: make(chan uint32, 1)}
	go a.read(attached)
	return a
}

func decode(b []byte, to any) error {
	if len(b) != binary.Size(to) {
		return ErrDamaged
	}
	_, err := binary.Decode(b, le, to)
	return err
}

func (a *Conn) Close() error { return a.c.Close() }

// Cut closes the connection, and the request that isn't answered yet fails with why. It may be called at any time.
func (a *Conn) Cut(why error) {
	a.why.CompareAndSwap(nil, &why)
	a.Close()
}

// End closes the connection of a process that has ended, once all that it sent
// is read.
func (a *Conn) End() {
	a.c.SetReadDeadline(time.Unix(1, 0))
	<-a.over
	a.c.Close()
}

// toEnd still reads what is there already after a deadline.
type toEnd struct{ net.Conn }

func (s toEnd) Read(b []byte) (int, error) {
	n, err := s.Conn.Read(b)
	c, ok := s.Conn.(syscall.Conn)
	if !ok || !errors.Is(err, os.ErrDeadlineExceeded) {
		return n, err
	}
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var failed error
	if err := raw.Control(func(fd uintptr) { n, failed = syscall.Read(int(fd), b) }); err != nil {
		return 0, err
	} else if failed != nil || n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

type answer struct {
	b   []byte
	err error
}

// Messages of the agent. Some answer no request.
const (
	done = iota
	failed
	loaded
	crashed
)

func (a *Conn) read(text bool) {
	defer close(a.over)
	for ; ; text = false {
		kind, b, err := a.message(text)
		switch {
		case err != nil:
		case kind == loaded && len(b) != 4:
			err = ErrDamaged
		case kind == loaded:
			a.latest.Lock()
			select { // only the latest counts
			case <-a.loads:
			default:
			}
			a.loads <- le.Uint32(b)
			a.latest.Unlock()
			continue
		case kind == crashed:
			if err = a.addCrash(b); err == nil {
				continue
			}
		}
		r := answer{b, err}
		if err == nil && kind == failed {
			r.err = refused(string(b))
		}
		if err == ErrDamaged {
			a.damaged()
		}
		select {
		case a.replies <- r:
		default:
			if r.err != nil && err == nil { // the last thing it says
				a.why.CompareAndSwap(nil, &r.err)
			} else if err == nil { // nobody asked
				err = a.damaged()
			}
		}
		if err != nil {
			close(a.replies)
			return
		}
	}
}

const longest = 65 << 20 // more than all stacks that the agent sends

func (a *Conn) message(text bool) (kind uint32, b []byte, err error) {
	var head [8]byte
	if _, err := io.ReadFull(a.c, head[:]); err != nil {
		return 0, nil, err
	}
	kind, n := le.Uint32(head[:]), uint64(le.Uint32(head[4:]))
	if kind > crashed && text {
		more, _ := io.ReadAll(io.LimitReader(a.c, 4096))
		return 0, nil, fmt.Errorf("the program can't load the agent: %s%s", head, more)
	}
	if kind > crashed || n > longest {
		return 0, nil, ErrDamaged
	}
	var buf bytes.Buffer // it only grows with what comes
	_, err = io.CopyN(&buf, a.c, int64(n))
	return kind, buf.Bytes(), err
}

func (a *Conn) reply() ([]byte, error) {
	r, ok := <-a.replies
	if !ok {
		return nil, io.EOF
	}
	return r.b, r.err
}

// ErrRestricted means that the program could be killed for what a request does.
var ErrRestricted = errors.New("the program restricts its own system calls (seccomp) and could be killed for a patch")

// goesOn is what lets threads go on that wait for hcc.
func goesOn(op uint32) bool { return op == opRelease || op == opResume || op == opThaw || op == opGo }

func (a *Conn) request(op uint32, body []byte) ([]byte, error) {
	if !goesOn(op) && a.restricted() {
		return nil, ErrRestricted
	}
	msg := le.AppendUint32(nil, op)
	msg = le.AppendUint32(msg, uint32(len(body)))
	a.asked.Store(op)
	a.since.Store(time.Now().UnixNano())
	defer a.since.Store(0)
	if _, err := a.c.Write(append(msg, body...)); err != nil {
		if _, why := a.reply(); errors.Is(why, ErrRefused) {
			err = why // the last thing it said
		}
		return nil, a.gone(err)
	}
	b, err := a.reply()
	return b, a.gone(err)
}

// ask makes a request whose answer is n numbers.
func (a *Conn) ask(op uint32, body []byte, n int) ([]uint64, error) {
	b, err := a.request(op, body)
	if err != nil {
		return nil, err
	}
	if len(b) != 8*n {
		return nil, a.damaged()
	}
	return registers(b), nil
}

func (a *Conn) number(op uint32, body []byte) (uint64, error) {
	v, err := a.ask(op, body, 1)
	if err != nil {
		return 0, err
	}
	return v[0], nil
}

// damaged ends the connection, so that the agent lets go of the program.
func (a *Conn) damaged() error {
	a.broken.Store(true)
	a.c.Close()
	return ErrDamaged
}

// ErrDamaged means that the agent's memory was overwritten, or that something
// else answers.
var ErrDamaged = errors.New("the program's answer to hcc is damaged, so it can't be patched anymore; restart it")

var ErrGone = pause.ErrGone

func (a *Conn) gone(err error) error {
	if why := a.why.Load(); why != nil && err != nil {
		return *why
	}
	if err != nil && a.broken.Load() {
		return ErrDamaged
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
		return ErrGone
	}
	return err
}

// Waiting returns how long the agent hasn't answered. It may be called at any time.
func (a *Conn) Waiting() time.Duration {
	if t := a.since.Load(); t != 0 {
		return time.Since(time.Unix(0, t))
	}
	return 0
}

// Loading reports whether the unanswered request needs the loader's lock. The program holds that while it loads a library.
func (a *Conn) Loading() bool {
	switch a.asked.Load() {
	case opDlsym, opSpare, opImages, opDlsymIn, opKeep:
		return true
	case opCall: // the agent waits no longer than this for the hook itself
		return a.Waiting() > time.Duration(a.hook.Load())+time.Second
	}
	return false
}

// change makes a request that changes the program, and its forks after it.
func (a *Conn) change(op uint32, body []byte) error {
	_, err := a.request(op, body)
	if err == nil {
		a.Forks.add(change{op: op, body: body})
	}
	return err
}

func exported(name string) string {
	if runtime.GOOS == "darwin" {
		return strings.TrimPrefix(name, "_")
	}
	return name
}

// Dlsym returns the address of an exported symbol, or 0.
func (a *Conn) Dlsym(name string) (uint64, error) {
	return a.number(opDlsym, []byte(exported(name)))
}

func (a *Conn) Write(addr uint64, b []byte, code bool) error {
	body := le.AppendUint64(nil, addr)
	kind := uint64(0)
	if code {
		kind = 1
	}
	return a.change(opWrite, append(le.AppendUint64(body, kind), b...))
}

// File takes the memory for code from a file at an offset (Linux). What Write
// puts there doesn't change the file. If it fails, the memory is as before.
func (a *Conn) File(addr, n, off uint64, path string) error {
	body := le.AppendUint64(le.AppendUint64(le.AppendUint64(nil, addr), n), off)
	_, err := a.request(opFile, append(body, path...))
	return err
}

// Describe gives debuggers an object file. The result is for Forget.
func (a *Conn) Describe(object []byte) (uint64, error) {
	return a.number(opDebug, object)
}

func (a *Conn) Forget(object uint64) error {
	_, err := a.request(opForget, le.AppendUint64(nil, object))
	return err
}

// Map gives the program memory at an address where it has none (Linux).
func (a *Conn) Map(addr, n uint64) error {
	return a.change(opMap, le.AppendUint64(le.AppendUint64(nil, addr), n))
}

// ThreadLocal gives a thread-local that a patch adds its place in the memory
// that each thread has for them. Its initial value is at addr.
func (a *Conn) ThreadLocal(offset, addr, n uint64) error {
	return a.change(opTls, le.AppendUint64(le.AppendUint64(le.AppendUint64(nil, offset), addr), n))
}

// Thread returns the id of the agent's thread (Linux).
func (a *Conn) Thread() (int, error) {
	id, err := a.number(opThread, nil)
	if err == nil {
		a.met(int(id))
	}
	return int(id), err
}

// Stacks does what a Pauser does with what it has learnt.
func (a *Conn) Stacks(own [][2]uint64, learnt []pause.Frame) ([]pause.Stack, error) {
	b, err := a.request(opStacks, nil)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "darwin" {
		return a.stacks(b)
	}
	walk, err := pause.Copy(int(a.PID), own, learnt, registers(b))
	if _, e := a.request(opThaw, nil); e != nil { // the threads go on
		return nil, e
	}
	if err != nil {
		return nil, err
	}
	return walk(), nil
}

func registers(b []byte) []uint64 {
	regs := make([]uint64, len(b)/8)
	for i := range regs {
		regs[i] = le.Uint64(b[i*8:])
	}
	return regs
}

// Threads does what a Pauser does.
func (a *Conn) Threads() (out []pause.Thread, err error) {
	if runtime.GOOS != "darwin" {
		b, err := a.request(opStacks, nil)
		if err != nil {
			return nil, err
		}
		out, err = pause.CopyThreads(int(a.PID), registers(b))
		if _, e := a.request(opThaw, nil); e != nil {
			return nil, e
		}
		return out, err
	}
	b, err := a.request(opThreads, nil)
	for err == nil && len(b) > 0 {
		var t struct {
			PC, SP, FP, Link uint64
			Regs             [31]uint64
			Low, From, Size  uint64
		}
		n, err := binary.Decode(b, le, &t)
		if err != nil || t.Size > uint64(len(b)-n) {
			return nil, a.damaged()
		}
		stack := b[n : n+int(t.Size)]
		out = append(out, pause.Thread{PC: t.PC, SP: t.SP, FP: t.FP, Link: t.Link, Regs: t.Regs[:], Low: t.Low, From: t.From, Stack: stack})
		b = b[n+len(stack):]
	}
	return out, err
}

// stacks reads a list of threads: id, CPU time, whether some calls are missing,
// stack pointer, where the stack begins, how many addresses, and those.
func (a *Conn) stacks(b []byte) (out []pause.Stack, err error) {
	for len(b) > 0 {
		if len(b) < 48 {
			return nil, a.damaged()
		}
		s := pause.Stack{Thread: le.Uint64(b), Ran: le.Uint64(b[8:]), Low: le.Uint64(b[32:])}
		s.Cut = le.Uint64(b[16:]) != 0
		s.Lost = s.Cut
		sp, n := le.Uint64(b[24:]), le.Uint64(b[40:])
		b = b[48:]
		if n > uint64(len(b)/8) {
			return nil, a.damaged()
		}
		for ; n > 0; n-- {
			s.At, s.SP = append(s.At, le.Uint64(b)), append(s.SP, sp)
			b = b[8:]
		}
		out = append(out, s)
	}
	return out, nil
}

// Avoid is code that no thread may be in, or return to.
type Avoid struct {
	Old    [][2]uint64
	Frames [][2]uint64 // sorted: functions that keep frame pointers (Linux)
	Own    [][2]uint64 // where the program and its libraries have code (Linux)
	Main   [][2]uint64 // the copies of main (Linux)
	Moment
}

// ErrStacks means that hotcraft can't tell whether a thread is in some code.
var ErrStacks = errors.New("the stacks of the threads can't be read")

// Busy means that a thread is in code to avoid.
type Busy struct {
	Which int  // of Avoid.Old; anything else means that it isn't known
	Held  bool // it's the held thread, so waiting is no use
}

func (b *Busy) Error() string { return "a thread is still in old code" }

// ErrBlind means that the program's stacks can't be read.
var ErrBlind = errors.New("hcc can't see which functions are running (ptrace is not available)")

// Sharing means that another process runs the same code in the same memory,
// and doesn't stand still with the program's threads.
type Sharing struct{ PID int }

func (e *Sharing) Error() string {
	return fmt.Sprintf("process %d shares the program's memory, and hcc can't stop it", e.PID)
}

func (a *Conn) sharing() error {
	var forks map[int]bool // they have memory of their own
	if a.family != nil {
		forks = a.family.PIDs()
		forks[int(a.family.program.PID)] = true
	}
	if pid := pause.Sharing(int(a.PID), forks); pid != 0 {
		return &Sharing{pid}
	}
	return nil
}

// Code is what a patch does to code that the program has. Each pair is an
// address and something about it.
type Code struct {
	Jumps [][2]uint64 // where to; see Prefixed
	Back  [][2]uint64 // the bytes to put there, up to 7, and their number in the highest byte
	Was   [][2]uint64 // the bytes that must still be there, or else nothing changes

	// Uses says for each address above where the library is that it belongs to,
	// or the program, and which other addresses the new code uses.
	Uses   map[uint64][]uint64
	Alone  string           // why this isn't for the program's forks too, if it isn't
	Looked map[*Conn]string // why each fork can't have it, if that depends on what it has in memory

	// Fits says why a fork can't have this together with a library that it
	// loaded itself. Forks call it at any time.
	Fits func(Loaded) error
}

// Prefixed is where a jump leads that begins with up to 2 bytes that change
// nothing. Only x86-64 has them.
func Prefixed(to uint64, n int) uint64 { return to | uint64(n)<<62 }

// Outside fails if a thread is in some code, or returns to it. The program is
// stopped by p.
func (a *Conn) Outside(p pause.Pauser, code []pause.Code, since time.Time) error {
	// One that crashed is in a signal handler now, so its stack says nothing.
	if yes, err := a.anyCrashed(); err != nil || yes {
		return errors.Join(&pause.InUse{Code: pause.Code{Name: "a function that crashed"}}, err)
	}
	return p.Outside(code, since)
}

// Stop has p stop the threads for f. Until they go on, the agent takes no lock
// that one of them may hold.
func (a *Conn) Stop(p pause.Pauser, busy pause.Busy, f func() error) (time.Duration, error) {
	still := func(yes uint64) error {
		_, err := a.request(opStill, le.AppendUint64(nil, yes))
		return err
	}
	if err := still(1); err != nil {
		return 0, err
	}
	defer still(0)
	return p.Do(busy, f)
}

// within finds threads that would go on in the middle of a jump's bytes, in
// garbage. Where a jump is one instruction, none can.
func (a *Conn) within(jumps [][2]uint64, size uint64) pause.Busy {
	if size == 4 || len(jumps) == 0 {
		return nil
	}
	at := slices.Clone(jumps)
	slices.SortFunc(at, func(a, b [2]uint64) int { return cmp.Compare(a[0], b[0]) })
	first, last := at[0][0], at[len(at)-1][0]+16
	return func(pc, on uint64) bool {
		if pc <= first || pc >= last {
			return false
		}
		i, _ := slices.BinarySearchFunc(at, pc, func(r [2]uint64, pc uint64) int { return cmp.Compare(r[0], pc) })
		if i == 0 || pc >= at[i-1][0]+size+at[i-1][1]>>62 {
			return false
		}
		return on == 0 || !a.CrashedAt(on)
	}
}

// Redirect makes all these changes at once. It returns how long the program
// was stopped. If p is nil or isn't allowed to stop the program's threads, the
// agent stops them; then *fallback says why.
//
// With avoid, it does nothing and returns a *Busy if a thread is in that code.
// It waits for up to a second until no thread is in what empty lists, or
// returns to it, and until no other process shares the program's memory.
func (a *Conn) Redirect(c Code, jump uint64, p pause.Pauser, fallback *string, avoid *Avoid, empty ...pause.Code) (time.Duration, error) {
	for end := time.Now().Add(time.Second); ; {
		d, err := a.redirect(c, jump, p, fallback, avoid, empty...)
		var with *Sharing
		if !errors.As(err, &with) || time.Now().After(end) {
			return d, err
		}
		// One that starts another program shares it for a moment.
		for is := true; is && time.Now().Before(end); is, _ = pause.Shares(int(a.PID), with.PID) {
			time.Sleep(200 * time.Microsecond)
		}
	}
}

func (a *Conn) redirect(c Code, jump uint64, p pause.Pauser, fallback *string, avoid *Avoid, empty ...pause.Code) (time.Duration, error) {
	if a.Partly() {
		return 0, ErrPartly
	}
	done := func(err error) error {
		err = closed(err)
		a.partly.Store(err == ErrPartly)
		if err == nil && len(c.Jumps)+len(c.Back) > 0 {
			a.Forks.add(change{code: &c, jump: jump, empty: empty})
		}
		return err
	}
	var body []byte
	for _, r := range c.Jumps {
		body = le.AppendUint64(le.AppendUint64(body, r[0]), r[1])
	}
	if _, err := a.request(opPrepare, body); err != nil {
		return 0, err
	}
	for op, code := range map[uint32][][2]uint64{opExpect: c.Was, opOriginal: c.Back} {
		if len(code) == 0 {
			continue
		}
		body = nil
		for _, r := range code {
			body = le.AppendUint64(le.AppendUint64(body, r[0]), r[1])
		}
		if _, err := a.request(op, body); err != nil {
			return 0, err
		}
	}
	made := pause.Latest()
	if err := a.sharing(); err != nil {
		return 0, err
	}
	// alone looks again once the threads stand still, and can't make another one.
	alone := func() error {
		if now := pause.Latest(); now != 0 && now == made {
			return nil
		}
		return a.sharing()
	}
	if p != nil {
		since := time.Now()
		d, err := a.Stop(p, a.within(c.Jumps, jump), func() error {
			if err := alone(); err != nil {
				return err
			}
			if avoid != nil {
				if yes, err := a.anyCrashed(); err != nil || yes {
					return errors.Join(&Busy{len(avoid.Old), true}, err)
				}
				if n, held := p.Active(avoid.Old, avoid.Frames, avoid.Own, avoid.Main, avoid.Thread, avoid.Stack); n >= 0 {
					return &Busy{n, held}
				}
			}
			if len(empty) > 0 {
				if err := a.Outside(p, empty, since); err != nil {
					return err
				}
			}
			_, err := a.request(opApply, nil)
			return done(err)
		})
		if !errors.Is(err, pause.ErrUnavailable) {
			return d, err
		}
		*fallback = err.Error()
	}
	var old [][2]uint64
	if avoid != nil {
		if runtime.GOOS != "darwin" {
			return 0, fmt.Errorf("%w: %s", ErrStacks, *fallback)
		}
		old = avoid.Old
	}
	if len(empty) > 0 && runtime.GOOS != "darwin" {
		return 0, ErrBlind
	}
	if len(old)+len(empty) > 0 {
		body = nil
		for _, o := range old {
			body = le.AppendUint64(le.AppendUint64(body, o[0]), o[1])
		}
		for _, e := range empty {
			body = le.AppendUint64(le.AppendUint64(body, e.From), e.To)
		}
		if _, err := a.request(opAvoid, body); err != nil {
			return 0, err
		}
	}
	var ns uint64
	var err error
	if runtime.GOOS != "linux" {
		ns, err = a.number(opCommit, nil)
	} else if _, err = a.request(opCommit, nil); err == nil { // the threads stand still
		if shared := alone(); shared != nil {
			_, err = a.request(opThaw, nil)
			return 0, cmp.Or(err, shared)
		}
		ns, err = a.number(opApply, nil)
	}
	if err = done(err); err != nil {
		var i int
		if _, no := fmt.Sscanf(err.Error(), "agent: "+inUse+"%d", &i); no != nil {
			return 0, err
		} else if i < len(old) {
			return 0, &Busy{i, false}
		} else if i -= len(old); i < len(empty) {
			return 0, &pause.InUse{Code: empty[i]}
		} else if len(old) > 0 {
			return 0, &Busy{-1, false}
		}
		return 0, &pause.InUse{Code: pause.Code{Name: "an unknown function"}}
	}
	return time.Duration(ns), nil
}

// Moment says whether the program can be patched now.
type Moment struct {
	Ready  bool // no hook is running, and a thread is held if one was asked for
	Called bool // the program has called hotcraft_frame()
	Thread int  // the held one (Linux)
	Stack  uint64
}

// Hold waits until no hook of the program is running. With want, it also makes
// the next thread that calls hotcraft_frame() stay there until Release, and
// waits for that. After the timeout, a thread that calls it is still held.
func (a *Conn) Hold(want bool, timeout time.Duration) (Moment, error) {
	w := uint64(0)
	if want {
		w = 1
	}
	v, err := a.ask(opHold, le.AppendUint64(le.AppendUint64(nil, w), uint64(timeout.Milliseconds())), 4)
	if err != nil {
		return Moment{}, err
	}
	return Moment{v[0] == 1, v[1] == 1, int(v[2]), v[3]}, nil
}

// Call runs a hook of the program, or of the library at an address. It reports
// false if the hook hasn't returned after the timeout.
func (a *Conn) Call(hook, arg uint64, timeout time.Duration, library uint64) (bool, error) {
	a.hook.Store(int64(timeout))
	v, err := a.number(opCall, le.AppendUint64(le.AppendUint64(le.AppendUint64(le.AppendUint64(nil, hook), arg), uint64(timeout.Milliseconds())), library))
	if err != nil {
		return false, closed(err)
	}
	return v == 1, nil
}

// Release lets the held thread go on.
func (a *Conn) Release() error {
	_, err := a.request(opRelease, nil)
	return err
}

// Pointers finds what in the program's writable memory looks like a pointer
// into one of these pieces: where it is, and its value without a tag in the
// upper 16 bits. That includes the stacks of other threads than the main one on
// Linux.
func (a *Conn) Pointers(into [][2]uint64) ([][2]uint64, error) {
	var body []byte
	for _, p := range into {
		body = le.AppendUint64(le.AppendUint64(body, p[0]), p[1])
	}
	b, err := a.request(opPointers, body)
	if err != nil {
		return nil, err
	}
	out := make([][2]uint64, len(b)/16)
	for i := range out {
		out[i] = [2]uint64{le.Uint64(b[16*i:]), le.Uint64(b[16*i+8:])}
	}
	return out, nil
}

// Spare is room for new thread-locals (Linux).
type Spare struct {
	Offset uint64 // from the thread pointer
	Image  uint64 // where new threads get their initial values from
	Here   uint64 // in the thread that answers
	Size   uint64
}

func (a *Conn) Spare() (s Spare, err error) {
	v, err := a.ask(opSpare, nil, 4)
	if err != nil {
		return s, err
	}
	return Spare{v[0], v[1], v[2], v[3]}, nil
}

// A Write is new content for memory with a protection as mprotect has it.
type Write struct {
	Addr uint64
	Prot int
	Data []byte
}

// Begin lets a program that was held go on, after the last changes: the
// writes, and jumps from pair[0] to pair[1].
func (a *Conn) Begin(pairs [][2]uint64, writes []Write) error {
	var body []byte
	for _, r := range pairs {
		body = le.AppendUint64(le.AppendUint64(body, r[0]), r[1])
	}
	if _, err := a.request(opPrepare, body); err != nil {
		return err
	}
	body = nil
	for _, w := range writes {
		body = le.AppendUint64(le.AppendUint64(le.AppendUint64(body, w.Addr), uint64(len(w.Data))), uint64(w.Prot))
		body = append(body, w.Data...)
	}
	a.Forks.begin()
	_, err := a.request(opBegin, body)
	return err
}

func (a *Conn) Read(addr, n uint64) (all []byte, err error) {
	for {
		part := min(n-uint64(len(all)), 1<<26)
		b, err := a.request(opRead, le.AppendUint64(le.AppendUint64(nil, addr+uint64(len(all))), part))
		if err != nil {
			return nil, closed(err)
		}
		if uint64(len(b)) != part {
			return nil, a.damaged()
		}
		if all = append(all, b...); uint64(len(all)) == n {
			return all, nil
		}
	}
}
