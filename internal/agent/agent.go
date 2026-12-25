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
	"strings"
	"sync/atomic"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

//go:embed lib/agent.c
var source []byte

var le = binary.LittleEndian

func Library() (string, error) { return Compile("agent", source) }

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
	since   atomic.Int64 // when the unanswered request was made
	replies chan answer
	loads   chan uint32
}

var ErrRefused = errors.New("agent")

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
	a := &Conn{c: c, replies: make(chan answer, 1), loads: make(chan uint32, 1)}
	go a.read()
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

type answer struct {
	b   []byte
	err error
}

func (a *Conn) read() {
	for {
		kind, b, err := a.message()
		if kind == 2 {
			select { // only the latest counts
			case <-a.loads:
			default:
			}
			a.loads <- le.Uint32(b)
			continue
		}
		if kind == 1 {
			err = fmt.Errorf("%w: %s", ErrRefused, b)
		}
		a.replies <- answer{b, err}
		if kind < 0 {
			close(a.replies)
			return
		}
	}
}

func (a *Conn) message() (kind int, b []byte, err error) {
	var head [8]byte
	if _, err := io.ReadFull(a.c, head[:]); err != nil {
		return -1, nil, err
	}
	if le.Uint32(head[:]) > 2 { // instead of the agent, the reason why it couldn't be loaded
		text, _ := io.ReadAll(a.c)
		return -1, nil, fmt.Errorf("the program can't load the agent: %s%s", head, text)
	}
	b = make([]byte, le.Uint32(head[4:]))
	if _, err := io.ReadFull(a.c, b); err != nil {
		return -1, nil, err
	}
	return int(le.Uint32(head[:])), b, nil
}

func (a *Conn) reply() ([]byte, error) {
	r, ok := <-a.replies
	if !ok {
		return nil, io.EOF
	}
	return r.b, r.err
}

func (a *Conn) request(op uint32, body []byte) ([]byte, error) {
	msg := le.AppendUint32(nil, op)
	msg = le.AppendUint32(msg, uint32(len(body)))
	a.since.Store(time.Now().UnixNano())
	defer a.since.Store(0)
	if _, err := a.c.Write(append(msg, body...)); err != nil {
		return nil, err
	}
	return a.reply()
}

// Waiting returns how long the agent hasn't answered. It may be called at any time.
func (a *Conn) Waiting() time.Duration {
	if t := a.since.Load(); t != 0 {
		return time.Since(time.Unix(0, t))
	}
	return 0
}

func exported(name string) string {
	if runtime.GOOS == "darwin" {
		return strings.TrimPrefix(name, "_")
	}
	return name
}

// Dlsym returns the address of an exported symbol, or 0.
func (a *Conn) Dlsym(name string) (uint64, error) {
	b, err := a.request(2, []byte(exported(name)))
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

// RegisterUnwind makes exceptions and backtraces work in loaded code.
func (a *Conn) RegisterUnwind(addr, n uint64) error {
	_, err := a.request(4, le.AppendUint64(le.AppendUint64(nil, addr), n))
	return err
}

// Describe gives debuggers an object file. The result is for Forget.
func (a *Conn) Describe(object []byte) (uint64, error) {
	b, err := a.request(70, object)
	if err != nil {
		return 0, err
	}
	return le.Uint64(b), nil
}

func (a *Conn) Forget(object uint64) error {
	_, err := a.request(71, le.AppendUint64(nil, object))
	return err
}

// Map gives the program memory at an address where it has none (Linux).
func (a *Conn) Map(addr, n uint64) error {
	_, err := a.request(74, le.AppendUint64(le.AppendUint64(nil, addr), n))
	return err
}

// Signal chooses the signal that stops threads (Linux), 0 for the usual one.
func (a *Conn) Signal(sig int) error {
	_, err := a.request(73, le.AppendUint64(nil, uint64(sig)))
	return err
}

// ThreadLocal gives a thread-local that a patch adds its place in the memory
// that each thread has for them. Its initial value is at addr.
func (a *Conn) ThreadLocal(offset, addr, n uint64) error {
	_, err := a.request(15, le.AppendUint64(le.AppendUint64(le.AppendUint64(nil, offset), addr), n))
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

// Stacks returns where the program's threads are: program counters and
// return addresses (macOS).
func (a *Conn) Stacks() ([]uint64, error) {
	b, err := a.request(10, nil)
	if err != nil {
		return nil, err
	}
	out := make([]uint64, len(b)/8)
	for i := range out {
		out[i] = le.Uint64(b[i*8:])
	}
	return out, nil
}

// Avoid is code that no thread may be in, or return to.
type Avoid struct {
	Old    [][2]uint64
	Frames [][2]uint64 // sorted: functions that keep frame pointers (Linux)
	Own    [][2]uint64 // where the program and its libraries have code (Linux)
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

// Code is what a patch does to code that the program has. Each pair is an
// address and something about it.
type Code struct {
	Jumps [][2]uint64 // where to
	Back  [][2]uint64 // the bytes to put there; a jump's size counts
	Was   [][2]uint64 // the bytes that must still be there, or else nothing changes
}

// Redirect makes all these changes at once. It returns how long the program
// was stopped. If p is nil or isn't allowed to stop the program's threads, the
// agent stops them; then *fallback says why.
//
// With avoid, it does nothing and returns a *Busy if a thread is in that code.
// It waits for up to a second until no thread is in what empty lists, or
// returns to it.
func (a *Conn) Redirect(c Code, jump uint64, p pause.Pauser, fallback *string, avoid *Avoid, empty ...pause.Code) (time.Duration, error) {
	var body []byte
	for _, r := range c.Jumps {
		body = le.AppendUint64(le.AppendUint64(body, r[0]), r[1])
	}
	if _, err := a.request(7, body); err != nil {
		return 0, err
	}
	for op, code := range map[uint32][][2]uint64{72: c.Was, 40: c.Back} {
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
	if p != nil {
		// A thread in the middle of a jump's bytes would go on in garbage.
		busy := func(pc uint64) bool {
			for _, r := range c.Jumps {
				if pc > r[0] && pc < r[0]+jump {
					return true
				}
			}
			return false
		}
		since := time.Now()
		d, err := p.Do(busy, func() error {
			if avoid != nil {
				if n, held := p.Active(avoid.Old, avoid.Frames, avoid.Own, avoid.Thread, avoid.Stack); n >= 0 {
					return &Busy{n, held}
				}
			}
			if len(empty) > 0 {
				if err := p.Outside(empty, since); err != nil {
					return err
				}
			}
			_, err := a.request(8, nil)
			return closed(err)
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
		if _, err := a.request(14, body); err != nil {
			return 0, err
		}
	}
	b, err := a.request(5, nil)
	if err != nil {
		var i int
		if _, no := fmt.Sscanf(err.Error(), "agent: in use: %d", &i); no != nil {
			return 0, closed(err)
		} else if i < len(old) {
			return 0, &Busy{i, false}
		} else if i -= len(old); i < len(empty) {
			return 0, &pause.InUse{Code: empty[i]}
		} else if len(old) > 0 {
			return 0, &Busy{-1, false}
		}
		return 0, &pause.InUse{Code: pause.Code{Name: "an unknown function"}}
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

// Call runs a hook of the program, or of the library at an address. It reports
// false if the hook hasn't returned after the timeout.
func (a *Conn) Call(hook, arg uint64, timeout time.Duration, library uint64) (bool, error) {
	b, err := a.request(12, le.AppendUint64(le.AppendUint64(le.AppendUint64(le.AppendUint64(nil, hook), arg), uint64(timeout.Milliseconds())), library))
	if err != nil {
		return false, closed(err)
	}
	return le.Uint64(b) == 1, nil
}

// Release lets the held thread go on.
func (a *Conn) Release() error {
	_, err := a.request(13, nil)
	return err
}

func (a *Conn) Read(addr, n uint64) ([]byte, error) {
	b, err := a.request(6, le.AppendUint64(le.AppendUint64(nil, addr), n))
	return b, closed(err)
}
