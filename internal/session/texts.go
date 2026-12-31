package session

import (
	"crypto/sha256"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"
)

// Its time doesn't tell when a file got the text it has: mv, cp -p, tar and
// rsync bring an old file back with its old time.

// texts is what each file had in it since when, as far as hotcraft has read it.
var texts past

type past struct {
	mu sync.Mutex
	of map[string][]placed
}

type placed struct {
	since int64
	is    version
	text  [sha256.Size]byte
}

// note keeps what a file had in it since the last change of its inode.
func (p *past) note(path string, is version, since int64, text [sha256.Size]byte) {
	if touched(path) != since {
		return // it may have been read after that change
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	all := p.of[path]
	if n := len(all); n > 0 && all[n-1].text != text && since < all[n-1].since {
		since = time.Now().UnixNano() // this file system doesn't count a new name as a change
	}
	i, found := slices.BinarySearchFunc(all, since, func(o placed, t int64) int { return int(min(max(o.since-t, -1), 1)) })
	switch {
	case found:
		all[i] = placed{since, is, text}
	case i > 0 && all[i-1].is == is && all[i-1].text == text:
		return
	default:
		all = slices.Insert(all, i, placed{since, is, text})
	}
	if p.of == nil {
		p.of = map[string][]placed{}
	}
	p.of[path] = all
}

func (p *past) at(path string, then int64) (text [sha256.Size]byte, known bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, o := range slices.Backward(p.of[path]) {
		if o.since <= then {
			return o.text, true
		}
	}
	return text, false
}

// kept reports whether a file certainly has the text that it had then.
func (p *past) kept(path string, then int64) bool {
	was, known := p.at(path, then)
	b, err := os.ReadFile(path)
	return known && err == nil && sha256.Sum256(b) == was
}

// had reports whether a file may have been in this version then.
func (p *past) had(path string, is version, then int64) bool {
	was, known := p.at(path, then)
	p.mu.Lock()
	defer p.mu.Unlock()
	i := slices.IndexFunc(p.of[path], func(o placed) bool { return o.is == is })
	return is.changed <= then && (!known || i < 0 || p.of[path][i].text == was)
}

// SavedSince returns the files that people edit and that were saved after a time.
func SavedSince(files []string, t time.Time) []string {
	return slices.DeleteFunc(newer(files, t), generated)
}

// newer returns the files that got the text they have after some time.
func newer(files []string, than time.Time) []string {
	then := than.UnixNano()
	return slices.DeleteFunc(slices.Clone(files), func(f string) bool {
		fi, err := os.Stat(f)
		if err != nil {
			return true
		}
		if fi.ModTime().UnixNano() > then || inode(fi.Sys().(*syscall.Stat_t)).changed <= then {
			return fi.ModTime().UnixNano() <= then
		}
		was, known := texts.at(f, then)
		b, err := os.ReadFile(f)
		return !known || err != nil || sha256.Sum256(b) == was
	})
}

// read notes what a file has in it.
func read(path string) {
	is, since := at(path), touched(path)
	if b, err := os.ReadFile(path); err == nil {
		texts.note(path, is, since, sha256.Sum256(b))
	}
}

// Note takes note of what was saved.
func (s *Session) Note(files map[string]bool) {
	for f := range files {
		read(f)
	}
}

// Since returns the files of the program that were saved after a time.
func (s *Session) Since(t time.Time) []string { return newer(s.Files(), t) }
