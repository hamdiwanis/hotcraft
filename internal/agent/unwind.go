package agent

import (
	"errors"
	"math"
	"os"
	"slices"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

const opUnwind = 4

// unwind is what unwinders have to know about one patch.
type unwind struct {
	by   int    // the number of the change that told those which were there, or -1
	code []byte // the start of the request, up to a pc
}

// unwinder is a module's own one, where it is in memory.
type unwinder struct {
	image.Unwinder
	id uint64
}

func aboutUnwind(code []byte, change bool, to []unwinder) []byte {
	word := func(b bool) uint64 {
		if b {
			return 1
		}
		return 0
	}
	out := le.AppendUint64(slices.Clone(code), word(change))
	for _, u := range to {
		out = le.AppendUint64(le.AppendUint64(le.AppendUint64(le.AppendUint64(out, u.id), u.Register), u.Search), word(u.Single))
	}
	return out
}

// RegisterUnwind makes exceptions and backtraces work in loaded code. pc is an
// address in it.
func (a *Conn) RegisterUnwind(addr, n, pc uint64) error {
	a.findUnwinders(0)
	code := le.AppendUint64(le.AppendUint64(le.AppendUint64(nil, addr), n), pc)
	body := aboutUnwind(code, true, a.unwindersAfter(0))
	if _, err := a.request(opUnwind, body); err != nil {
		return closed(err)
	}
	a.Forks.add(change{op: opUnwind, body: body, fresh: true})
	return nil
}

// Meet tells the unwinders in the latest list of libraries about the code from
// before they were loaded.
func (a *Conn) Meet() error {
	return a.meet(a.Forks.unwinds(math.MaxInt), 0, true)
}

// meet is for the libraries after an ID. known is the code that is there.
func (a *Conn) meet(known [][]byte, after uint64, changes bool) error {
	if len(known) == 0 {
		return nil
	}
	to := a.findUnwinders(after)
	for _, code := range known {
		if len(to) == 0 {
			break
		}
		body := aboutUnwind(code, changes, to)
		if _, err := a.request(opUnwind, body); err != nil {
			for _, u := range to {
				delete(a.unwinders, u.id)
			}
			return closed(err)
		}
		if changes {
			a.Forks.add(change{op: opUnwind, body: body})
		}
	}
	return nil
}

// repeatUnwind tells the unwinders that a fork shares with the program, and its
// own ones.
func (k *fork) repeatUnwind(c *change) error {
	for try := 0; ; try++ {
		if _, err := k.Images(); err != nil {
			return err
		}
		body := c.body[:32:32]
		for b := c.body[32:]; len(b) > 0; b = b[32:] {
			if le.Uint64(b) <= k.LastImage {
				body = append(body, b[:32]...)
			}
		}
		if c.fresh {
			body = append(body, aboutUnwind(nil, false, k.unwindersAfter(k.LastImage))[8:]...)
		}
		if _, err := k.request(opUnwind, body); err == nil || !errors.Is(closed(err), ErrClosed) || try == 5 {
			return err
		}
		time.Sleep(time.Millisecond << (2 * try))
	}
}

// unwinds returns what a process knows that has so many changes.
func (f *Forks) unwinds(has int) (out [][]byte) {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.unwind {
		if u.by < has {
			out = append(out, u.code)
		}
	}
	return out
}

// findUnwinders looks into the libraries after an ID that it hasn't seen, and
// returns the unwinders there.
func (a *Conn) findUnwinders(after uint64) (found []unwinder) {
	if a.unwinders == nil {
		a.unwinders = map[uint64]*image.Unwinder{}
	}
	for _, l := range a.images {
		if _, seen := a.unwinders[l.ID]; seen || l.ID <= after {
			continue
		}
		u := image.UnwinderOf(a.file(l))
		if u != nil {
			for _, at := range []*uint64{&u.Register, &u.Search} {
				if *at != 0 {
					*at += l.Slide
				}
			}
			if u.Register != 0 {
				found = append(found, unwinder{*u, l.ID})
			}
		}
		a.unwinders[l.ID] = u
	}
	return found
}

func (a *Conn) unwindersAfter(id uint64) (out []unwinder) {
	for _, l := range a.images {
		if u := a.unwinders[l.ID]; l.ID > id && u != nil && u.Register != 0 {
			out = append(out, unwinder{*u, l.ID})
		}
	}
	return out
}

// file returns where hcc finds what a module was loaded from.
func (a *Conn) file(l Loaded) string {
	if l.From == a.Exe {
		return pause.Proc(int(a.PID), "exe")
	}
	for _, path := range []string{l.Path, pause.Proc(int(a.PID), "root") + l.Path} {
		if fi, err := os.Stat(path); err == nil && fi.Sys().(*syscall.Stat_t).Ino == l.Inode {
			return path
		}
	}
	return ""
}

// NoUnwinder looks for a module whose own unwinder can't be told about new code
// in the one at an address. An exception there would end the program. The path
// is that of the file.
func (a *Conn) NoUnwinder(from uint64) (path string, found bool) {
	a.findUnwinders(0)
	for _, l := range a.images {
		if u := a.unwinders[l.ID]; u != nil && u.Register == 0 && (u.Lent || l.From == from) {
			return a.named(l), true
		}
	}
	return "", false
}

// OldUnwinders returns the files of all such modules, as far as hcc has looked.
func (a *Conn) OldUnwinders() (paths []string) {
	for _, l := range a.images {
		if u := a.unwinders[l.ID]; u != nil && u.Register == 0 {
			paths = append(paths, a.named(l))
		}
	}
	return paths
}

func (a *Conn) named(l Loaded) string {
	if l.From == a.Exe {
		path, _ := os.Readlink(a.file(l))
		return path
	}
	return l.Path
}
