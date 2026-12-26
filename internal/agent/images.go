package agent

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

type Image struct {
	ID         uint64 // another one each time a library is loaded
	Slide      uint64
	From, To   uint64
	TLSModule  uint64
	TLSOffset  uint64 // from the thread pointer, if its thread-locals are at the same place in all threads
	Inode      uint64 // of the file, when it was loaded, like the next two
	Size       uint64
	ModifiedAt uint64
}

type Loaded struct {
	Image
	Path string
}

func (a *Conn) Images() ([]Loaded, error) {
	b, err := a.request(60, nil)
	if err != nil {
		return nil, err
	}
	var out []Loaded
	for r := bytes.NewReader(b); r.Len() > 0; {
		var l Loaded
		var n uint64
		if err := errors.Join(binary.Read(r, le, &l.Image), binary.Read(r, le, &n)); err != nil || n > uint64(r.Len()) {
			return nil, a.damaged()
		}
		path := make([]byte, n)
		r.Read(path)
		l.Path = string(path)
		out = append(out, l)
	}
	a.images = out
	return out, nil
}

// ErrClosed means that the program closed a library, and nothing was patched.
var ErrClosed = errors.New("the program closed a library just now")

// ErrPartly means that the system let the agent write only a part of a change,
// and not even take that back.
var ErrPartly = errors.New("the system stopped hcc in the middle of a change, " + partly)

// ErrForbidden means that the program, or what started it, has the system refuse
// new code.
var ErrForbidden = errors.New("the program doesn't allow new code in its memory") // as in agent.c

// ErrTaken means that the first pool isn't free any more.
var ErrTaken = errors.New("the program uses the memory that new code should get") // as in agent.c

func refused(why string) error {
	for _, e := range []error{ErrForbidden, ErrTaken} {
		if why == e.Error() {
			return e
		}
	}
	return fmt.Errorf("%w: %s", ErrRefused, why)
}

// Partly says whether that has happened. Nothing can be patched any more.
func (a *Conn) Partly() bool { return a.partly.Load() }

const partly = "and only some functions have their new code" // as in agent.c

func closed(err error) error {
	if err != nil && strings.HasSuffix(err.Error(), partly) {
		return ErrPartly
	}
	if err != nil && strings.HasSuffix(err.Error(), "a library was closed") {
		return ErrClosed
	}
	return err
}

// DlsymIn looks in the library at an address, and in those it needs.
func (a *Conn) DlsymIn(library uint64, name string) (uint64, error) {
	return a.number(61, append(le.AppendUint64(nil, library), exported(name)...))
}

// Keep has the library at an address stay loaded. It reports false if there is
// none any more.
func (a *Conn) Keep(library uint64) (bool, error) {
	v, err := a.number(65, le.AppendUint64(nil, library))
	return v == 1, err
}

// NewPool returns memory that a jump in the given range reaches, and that
// reaches all of it.
func (a *Conn) NewPool(from, to, size uint64) (uint64, error) {
	body := func(from, to uint64) []byte {
		return le.AppendUint64(le.AppendUint64(le.AppendUint64(nil, from), to), size)
	}
	at, err := a.number(62, body(from, to))
	if err != nil {
		return 0, err
	}
	a.Forks.add(change{op: 62, body: body(at, 0)})
	return at, nil
}

// WriteIn is Write for the data of a library.
func (a *Conn) WriteIn(addr uint64, b []byte) error {
	_, err := a.request(3, append(le.AppendUint64(le.AppendUint64(nil, addr), 2), b...))
	return closed(err)
}

// HoldLoads has threads that load a library wait for Go, 5 seconds at most.
func (a *Conn) HoldLoads() error {
	return a.change(63, le.AppendUint64(nil, 1))
}

// Loads gets a number when a thread waits, or when a library was loaded in a
// program that was running before the agent was in it.
func (a *Conn) Loads() <-chan uint32 { return a.loads }

// Later has Loads get a number again, unless there is a newer one.
func (a *Conn) Later(n uint32) {
	a.latest.Lock()
	defer a.latest.Unlock()
	select {
	case a.loads <- n:
	default:
	}
}

// Claim reports whether a thread still waits. If so, it does for 5 seconds more.
func (a *Conn) Claim() (bool, error) {
	v, err := a.number(66, nil)
	return v > 0, err
}

func (a *Conn) Go(n uint32) error {
	_, err := a.request(64, le.AppendUint64(nil, uint64(n)))
	return err
}

// WithThreads returns where the library with this TLSModule starts, or the
// program. It uses the latest list.
func (a *Conn) WithThreads(module uint64) uint64 {
	for _, l := range a.images {
		if l.TLSModule == module {
			return l.From
		}
	}
	return 0
}
