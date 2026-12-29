package compdb

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"
)

// Files has the files that commands read options from, by path. It keeps what
// they had: some builds write such a file for one command, and then delete it.
type Files map[string]file

type file struct {
	at   stamp
	text string
	read bool
}

type stamp struct{ size, changed int64 }

func (f Files) read(path string) (text string, ok bool) {
	is := f[path]
	if now, there := stat(path); there && (now != is.at || !is.read) {
		is.at = now
		if b, err := os.ReadFile(path); err == nil {
			is.text, is.read = string(b), true
		}
	}
	if f != nil {
		f[path] = is
	}
	return is.text, is.read
}

func stat(path string) (stamp, bool) {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return stamp{}, false
	}
	return stamp{fi.Size(), fi.ModTime().UnixNano()}, true
}

func (f Files) Copy() Files {
	out := Files{}
	maps.Copy(out, f)
	return out
}

// Changed lists those that were written since. One that is empty may only be on
// its way to a new text.
func (f Files) Changed() []string {
	var out []string
	for _, path := range slices.Sorted(maps.Keys(f)) {
		now, there := stat(path)
		if there && now != f[path].at && (now.size > 0 || time.Since(time.Unix(0, now.changed)) > time.Second) {
			out = append(out, path)
		}
	}
	return out
}

// Latest returns when one of them was written last.
func (f Files) Latest() (t int64) {
	for _, is := range f {
		t = max(t, is.at.changed)
	}
	return t
}

func sum(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

// Sums returns what identifies the texts.
func (f Files) Sums() map[string]string {
	out := map[string]string{}
	for path, is := range f {
		if is.read {
			out[path] = sum(is.text)
		}
	}
	return out
}

// Freeze is Respond for a command of a build that is over. Its arguments stay as they
// are when a file changes, until another build runs. used are the sums of the response
// files that the build has put in their place. One that has another text by now was only
// there for a moment.
func (e *Entry) Freeze(files Files, used map[string]string) {
	for path, was := range used {
		if text, ok := files.read(path); ok && sum(text) == was {
			e.keep(path, was)
		}
	}
	for _, path := range e.Respond(files) {
		text, _ := files.read(path)
		e.keep(path, sum(text))
	}
}

func (e *Entry) keep(path, is string) {
	if e.sums = maps.Clone(e.sums); e.sums == nil {
		e.sums = map[string]string{}
	}
	e.sums[path] = is
}

// Follow returns the entry with what those files say now.
func (e Entry) Follow(files Files) Entry {
	for _, path := range slices.Sorted(maps.Keys(e.sums)) {
		if text, ok := files.read(path); ok {
			e.keep(path, sum(text))
		}
	}
	return e
}

// others lists the files among them that aren't the same for another entry.
func (e *Entry) others(o *Entry) (out []string) {
	for _, path := range slices.Sorted(maps.Keys(e.sums)) {
		if e.sums[path] != o.sums[path] {
			out = append(out, path)
		}
	}
	return out
}

// Lost reports whether the command of an earlier entry can't be run any more: the
// compiler itself reads such a file.
func (e *Entry) Lost(old *Entry) bool {
	files := e.others(old)
	return slices.ContainsFunc(old.specs(), func(path string) bool { return slices.Contains(files, path) })
}
