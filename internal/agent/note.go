package agent

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"
)

// Note is what hotcraft leaves in a program about itself, for another one that
// comes later and reads it from outside.
type Note struct {
	PID       int
	At        time.Time // of the last change
	Patched   []string  // functions
	More      int       // whose names aren't there
	Counting  bool      // hcc ran has changed the start of functions
	Libraries []Edited  // with functions that were patched
}

// Edited is a library that hcc has patched.
type Edited struct {
	Path string
	PID  int // of the hcc that did it
	At   time.Time
}

const (
	noteMark = "hotcraft was here:"
	noteRoom = 4000 // of the 4032 bytes that the agent has
)

// FindNote returns the note in a piece of the program's memory, if there is one.
func FindNote(b []byte) (n Note, ok bool) {
	_, b, ok = bytes.Cut(b, []byte(noteMark))
	return n, ok && json.NewDecoder(bytes.NewReader(b)).Decode(&n) == nil
}

// Changed reports whether the program isn't what its file has any more. That
// doesn't count its libraries.
func (n *Note) Changed() bool { return len(n.Patched)+n.More > 0 || n.Counting }

// Add notes that these functions have new code.
func (n *Note) Add(functions []string) {
	n.At, n.Patched = time.Now(), slices.Concat(n.Patched, functions)
	slices.Sort(n.Patched)
	n.Patched = slices.Compact(n.Patched)
}

// AddLibrary notes that a library has new code.
func (n *Note) AddLibrary(path string) {
	n.At = time.Now()
	others := slices.DeleteFunc(slices.Clone(n.Libraries), func(l Edited) bool { return l.Path == path })
	n.Libraries = append(others, Edited{path, n.PID, n.At})
}

// When says what time it was.
func When(t time.Time) string {
	if time.Since(t) > 12*time.Hour {
		return t.Local().Format("2 January 15:04")
	}
	return t.Local().Format("15:04")
}

// text has some of the functions, as many as fit.
func (n Note) text() []byte {
	all, more := n.Patched, n.More
	for some := min(len(all), 20); ; some-- {
		if some < 0 {
			some, more, n.Libraries = 0, more+1, nil // too many to say which
		}
		n.Patched, n.More = all[:some], more+len(all)-some
		if b, err := json.Marshal(n); err != nil || len(b) <= noteRoom {
			return b
		}
	}
}

// Mark says what the agent has to do when hotcraft ends, and what it says about
// it then. hooks still have to run then: functions with an argument each, and
// where their library is, or 0. It counts from now on, or from the next jump
// that is written.
func (a *Conn) Mark(now bool, hooks [][3]uint64, n Note) error {
	next := uint64(1)
	if now {
		next = 0
	}
	text := n.text()
	b := le.AppendUint64(le.AppendUint64(nil, next), uint64(len(hooks)))
	for _, h := range hooks {
		b = le.AppendUint64(le.AppendUint64(le.AppendUint64(b, h[0]), h[1]), h[2])
	}
	_, err := a.request(opMark, append(b, text...))
	if err == nil { // its forks run no hooks
		a.Forks.add(change{op: opMark, body: append(le.AppendUint64(le.AppendUint64(nil, next), 0), text...)})
	}
	return err
}
