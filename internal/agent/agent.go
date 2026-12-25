// Package agent talks to the library that hotcraft loads into the program.
package agent

import (
	"bytes"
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
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

//go:embed lib/agent.c
var agentC []byte

//go:embed lib/crash.c
var crashC []byte

var source = slices.Concat(agentC, crashC)

var le = binary.LittleEndian

func Library() (string, error) { return Compile("agent", source) }

// LateLibrary is for a program that runs already, which has little room for
// another library's thread-locals.
func LateLibrary() (string, error) {
	return Compile("agent", slices.Concat([]byte("#define LATE\n"), source))
}

// It is built with the user's own compiler the first time, and kept.
func Compile(name string, source []byte) (string, error) {
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	args := []string{"-std=gnu11", "-O1", "-g", "-x", "c", "-", "-shared", "-fPIC", "-pthread"}
	ext := ".so"
	if runtime.GOOS == "darwin" {
		ext = ".dylib"
	} else {
		args = append(args, "-ldl")
	}
	sum := sha256.Sum256(append([]byte(cc+runtime.GOARCH), source...))
	path := filepath.Join(cache, "hotcraft", name+"-"+hex.EncodeToString(sum[:8])+ext)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	tmp := fmt.Sprintf("%s.%d", path, os.Getpid())
	cmd := exec.Command(cc, append(args, "-o", tmp)...)
	cmd.Stdin = bytes.NewReader(source)
	if out, err := cmd.CombinedOutput(); errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("there is no C compiler %q, which hcc needs once to build a small library; install gcc or clang (on a Mac: xcode-select --install), or name yours in CC", cc)
	} else if err != nil {
		return "", fmt.Errorf("compiling the %s with %s: %w\n%s", name, cc, err, out)
	}
	return path, os.Rename(tmp, path)
}

type Hello struct {
	Slide, Exe, Pool, PoolSize, Page, PID uint64
	AtFrame                               uint64 // what hotcraft_frame() has to call
}

type Conn struct {
	c net.Conn
	Hello
	crashes []*Crash // not asked for yet
}

// Accept waits for the agent to connect.
func Accept(l net.Listener) (*Conn, error) {
	c, err := l.Accept()
	if err != nil {
		return nil, err
	}
	return Greet(c)
}

// Greet waits for the first message of an agent.
func Greet(c net.Conn) (*Conn, error) {
	a := &Conn{c: c}
	b, err := a.reply()
	if err != nil {
		c.Close()
		return nil, err
	}
	if len(b) != binary.Size(a.Hello) {
		c.Close()
		return nil, errors.New("unexpected greeting from the agent")
	}
	_, err = binary.Decode(b, le, &a.Hello)
	return a, err
}

func (a *Conn) Close() error { return a.c.Close() }

func (a *Conn) reply() ([]byte, error) {
	for {
		kind, b, err := a.receive()
		switch {
		case err != nil:
			return nil, err
		case kind == crashed:
			if err := a.addCrash(b); err != nil {
				return nil, err
			}
		case kind != 0:
			return nil, fmt.Errorf("agent: %s", b)
		default:
			return b, nil
		}
	}
}

func (a *Conn) receive() (uint32, []byte, error) {
	var head [8]byte
	if _, err := io.ReadFull(a.c, head[:]); err != nil {
		return 0, nil, err
	}
	if le.Uint32(head[:]) > crashed { // instead of the agent, the reason why it couldn't be loaded
		text, _ := io.ReadAll(a.c)
		return 0, nil, fmt.Errorf("the program can't load the agent: %s%s", head, text)
	}
	b := make([]byte, le.Uint32(head[4:]))
	_, err := io.ReadFull(a.c, b)
	return le.Uint32(head[:]), b, err
}

func (a *Conn) request(op uint32, body []byte) ([]byte, error) {
	msg := le.AppendUint32(nil, op)
	msg = le.AppendUint32(msg, uint32(len(body)))
	if _, err := a.c.Write(append(msg, body...)); err != nil {
		return nil, gone(err)
	}
	b, err := a.reply()
	return b, gone(err)
}

// ErrGone means that nothing in the process listens to hotcraft anymore.
var ErrGone = errors.New("the program closed its connection to hotcraft, or replaced itself with exec, and can't be patched anymore; restart it")

func gone(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
		return ErrGone
	}
	return err
}

// Dlsym returns the address of an exported symbol, or 0.
func (a *Conn) Dlsym(name string) (uint64, error) {
	if runtime.GOOS == "darwin" && len(name) > 0 && name[0] == '_' {
		name = name[1:]
	}
	b, err := a.request(2, []byte(name))
	if err != nil {
		return 0, err
	}
	return le.Uint64(b), nil
}

func (a *Conn) Write(addr uint64, b []byte, code bool) error {
	body := le.AppendUint64(nil, addr)
	kind := uint64(0)
	if code {
		kind = 1
	}
	_, err := a.request(3, append(le.AppendUint64(body, kind), b...))
	return err
}

// RegisterUnwind makes exceptions and backtraces work in loaded code. pc is an
// address in it.
func (a *Conn) RegisterUnwind(addr, n, pc uint64) error {
	_, err := a.request(4, le.AppendUint64(le.AppendUint64(le.AppendUint64(nil, addr), n), pc))
	return err
}

// Thread returns the id of the agent's thread (Linux).
func (a *Conn) Thread() (int, error) {
	b, err := a.request(9, nil)
	if err != nil {
		return 0, err
	}
	return int(le.Uint64(b)), nil
}

// Stacks returns where the program's threads are.
func (a *Conn) Stacks() ([]pause.Stack, error) {
	b, err := a.request(10, nil)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "darwin" {
		return stacks(b)
	}
	regs := make([]uint64, len(b)/8)
	for i := range regs {
		regs[i] = le.Uint64(b[i*8:])
	}
	walk, err := pause.Copy(int(a.PID), a.Pool, regs)
	if _, e := a.request(35, nil); e != nil { // the threads go on
		return nil, e
	}
	if err != nil {
		return nil, err
	}
	return walk(), nil
}

// stacks reads a list of threads: id, CPU time, how many addresses, and those.
func stacks(b []byte) (out []pause.Stack, err error) {
	for len(b) > 0 {
		if len(b) < 24 {
			return nil, errors.New("unexpected list of threads from the agent")
		}
		s := pause.Stack{Thread: le.Uint64(b), Ran: le.Uint64(b[8:])}
		n := le.Uint64(b[16:])
		b = b[24:]
		if n > uint64(len(b)/8) {
			return nil, errors.New("unexpected list of threads from the agent")
		}
		for ; n > 0; n-- {
			s.At = append(s.At, le.Uint64(b))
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

// Redirect makes each function at pair[0] jump to pair[1], all at once. It
// returns how long the program was stopped. If p is nil or isn't allowed to
// stop the program's threads, the agent stops them; then *fallback says why.
//
// With avoid, it does nothing and returns a *Busy if a thread is in that code.
// Each pair of was is an address and the bytes that must still be there, or
// else nothing changes; a jump's size counts.
func (a *Conn) Redirect(pairs [][2]uint64, jump uint64, p pause.Pauser, fallback *string, avoid *Avoid, was ...[2]uint64) (time.Duration, error) {
	return a.replace(7, pairs, jump, p, fallback, avoid, was...)
}

// Restore does the same with the bytes in pair[1] instead of a jump there.
func (a *Conn) Restore(pairs [][2]uint64, jump uint64, p pause.Pauser, fallback *string) (time.Duration, error) {
	return a.replace(16, pairs, jump, p, fallback, nil)
}

func (a *Conn) replace(op uint32, pairs [][2]uint64, jump uint64, p pause.Pauser, fallback *string, avoid *Avoid, was ...[2]uint64) (time.Duration, error) {
	var body []byte
	for _, r := range pairs {
		body = le.AppendUint64(le.AppendUint64(body, r[0]), r[1])
	}
	if _, err := a.request(op, body); err != nil {
		return 0, err
	}
	if len(was) > 0 {
		body = nil
		for _, r := range was {
			body = le.AppendUint64(le.AppendUint64(body, r[0]), r[1])
		}
		if _, err := a.request(72, body); err != nil {
			return 0, err
		}
	}
	if p != nil {
		// A thread in the middle of a jump's bytes would go on in garbage.
		busy := func(pc uint64) bool {
			for _, r := range pairs {
				if pc > r[0] && pc < r[0]+jump {
					return true
				}
			}
			return false
		}
		d, err := p.Do(busy, func() error {
			if avoid != nil {
				// It is in a signal handler now, so its stack says nothing.
				if yes, err := a.anyCrashed(); err != nil || yes {
					return errors.Join(&Busy{len(avoid.Old), true}, err)
				}
				if n, held := p.Active(avoid.Old, avoid.Frames, a.Pool, avoid.Thread, avoid.Stack); n >= 0 {
					return &Busy{n, held}
				}
			}
			_, err := a.request(8, nil)
			return err
		})
		if !errors.Is(err, pause.ErrUnavailable) {
			return d, err
		}
		*fallback = err.Error()
	}
	if avoid != nil {
		if runtime.GOOS != "darwin" {
			return 0, fmt.Errorf("%w: %s", ErrStacks, *fallback)
		}
		body = body[:0]
		for _, o := range avoid.Old {
			body = le.AppendUint64(le.AppendUint64(body, o[0]), o[1])
		}
		if _, err := a.request(14, body); err != nil {
			return 0, err
		}
	}
	b, err := a.request(5, nil)
	if err != nil {
		return 0, err
	}
	if le.Uint64(b) == ^uint64(0) {
		all, err := a.Stacks()
		var at []uint64
		for _, t := range all {
			at = append(at, t.At...)
		}
		n := slices.IndexFunc(avoid.Old, func(o [2]uint64) bool {
			return slices.ContainsFunc(at, func(pc uint64) bool { return pc > o[0] && pc < o[1] })
		})
		return 0, errors.Join(&Busy{n, false}, err)
	}
	return time.Duration(le.Uint64(b)), nil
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
	b, err := a.request(11, le.AppendUint64(le.AppendUint64(nil, w), uint64(timeout.Milliseconds())))
	if err != nil {
		return Moment{}, err
	}
	at := func(i int) uint64 { return le.Uint64(b[i*8:]) }
	return Moment{at(0) == 1, at(1) == 1, int(at(2)), at(3)}, nil
}

// Call runs a hook of the program. It reports false if the hook hasn't
// returned after the timeout.
func (a *Conn) Call(hook, arg uint64, timeout time.Duration) (bool, error) {
	b, err := a.request(12, le.AppendUint64(le.AppendUint64(le.AppendUint64(nil, hook), arg), uint64(timeout.Milliseconds())))
	if err != nil {
		return false, err
	}
	return le.Uint64(b) == 1, nil
}

// Release lets the held thread go on.
func (a *Conn) Release() error {
	_, err := a.request(13, nil)
	return err
}

// Pointers finds what in the program's writable memory looks like a pointer
// into one of these pieces: where it is, and its value. The program's own
// thread stacks are part of that memory on Linux.
func (a *Conn) Pointers(into [][2]uint64) ([][2]uint64, error) {
	var body []byte
	for _, p := range into {
		body = le.AppendUint64(le.AppendUint64(body, p[0]), p[1])
	}
	b, err := a.request(41, body)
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
	b, err := a.request(51, nil)
	if err != nil {
		return s, err
	}
	_, err = binary.Decode(b, le, &s)
	return s, err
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
	if _, err := a.request(7, body); err != nil {
		return err
	}
	body = nil
	for _, w := range writes {
		body = le.AppendUint64(le.AppendUint64(le.AppendUint64(body, w.Addr), uint64(len(w.Data))), uint64(w.Prot))
		body = append(body, w.Data...)
	}
	_, err := a.request(50, body)
	return err
}

func (a *Conn) Read(addr, n uint64) ([]byte, error) {
	return a.request(6, le.AppendUint64(le.AppendUint64(nil, addr), n))
}
