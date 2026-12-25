package session

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/attach"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

// brought has the sources of the libraries that forks loaded themselves.
type brought struct {
	mu sync.Mutex
	in map[string][]compdb.Entry
}

func (b *brought) sources(entries []compdb.Entry, l agent.Loaded) []compdb.Entry {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := fmt.Sprint(l.Path, l.ModifiedAt, len(entries))
	if _, ok := b.in[key]; !ok {
		if b.in == nil {
			b.in = map[string][]compdb.Entry{}
		}
		b.in[key] = nil
		for _, m := range inLibrary(entries, openLibrary(l.Path)) {
			b.in[key] = append(b.in[key], m.Entry)
		}
	}
	return b.in[key]
}

// fitting returns what tells the forks which libraries of their own were built
// from other versions of files than what the program has with this save.
func (q *search) fitting(units []*unit, joined []string) func(agent.Loaded) error {
	s := q.Session
	var made []map[string]version
	for _, m := range q.mods {
		for _, p := range m.parts {
			is := s.due(p, units).made
			if is == nil && slices.Contains(units, p.unit) {
				is = versions(p.unit.files())
			}
			made = append(made, is)
		}
	}
	for _, src := range joined {
		made = append(made, q.unit(src).last.made)
	}
	entries := s.entries
	return func(l agent.Loaded) error {
		if system(l.Path) {
			return nil
		}
		in := s.brought.sources(entries, l)
		if len(in) == 0 {
			return nil
		}
		now, v := map[string]version{}, s.view()
		for _, m := range made {
			maps.Copy(now, m)
		}
		for _, e := range in {
			built := int64(l.ModifiedAt)
			if fi, err := os.Stat(e.Made()); err == nil {
				built = min(built, fi.ModTime().UnixNano())
			}
			for _, f := range v.named([]string{e.Source}, now) {
				if is, ok := now[f]; ok && !v.had(f, built, is) {
					return fmt.Errorf("it loaded %s itself, which was built with another %s", filepath.Base(l.Path), filepath.Base(f))
				}
			}
		}
		return nil
	}
}

// had reports whether a file had the text of a version at a time.
func (v *view) had(path string, at int64, is version) bool {
	sum, ok := v.sum(path, is)
	r := &v.s.recent
	r.mu.Lock()
	defer r.mu.Unlock()
	var last version
	for was := range r.sums[path] {
		if was.changed <= at && was.changed > last.changed {
			last = was
		}
	}
	return ok && last != version{} && r.sums[path][last] == sum
}

// forked waits until the processes that the program forked have the patch too.
// It returns how many do, and which of the program's processes don't.
func (s *Session) forked() (n int, behind []agent.Behind) {
	forks := s.Conn.Forks
	var lost []int
	for range 5 {
		n, behind = forks.Settle(s.since)
		met := forks.PIDs()
		lost, _ = s.siblings(look())
		lost = slices.DeleteFunc(lost, func(pid int) bool { return met[pid] })
		if len(lost) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond) // a new one connects in a moment
	}
	for _, pid := range lost {
		behind = append(behind, agent.Behind{PID: pid, Why: "it isn't connected to hcc"})
	}
	return n, behind
}

// siblings lists the other processes that run the program's executable: those
// that come from the program, and those that no hcc has started.
func (s *Session) siblings(ps processes) (relatives, strangers []int) {
	program, command, socket := int(s.Conn.PID), 0, ""
	if s.Cmd != nil {
		command, socket = s.Cmd.Process.Pid, s.door.l.Addr().String()
	}
	name, own, hcc := filepath.Base(ps.name(program)), ps.exe(program), filepath.Base(ps.name(os.Getpid()))
	if own == "" {
		return nil, nil
	}
	for _, pid := range ps.all() {
		if pid == program || filepath.Base(ps.name(pid)) != name || ps.exe(pid) != own {
			continue
		}
		up := pid
		for up > 1 && up != program && up != command && filepath.Base(ps.name(up)) != hcc {
			up = ps.parent(up)
		}
		if up == program || up == command || socket != "" && ps.orphan(pid, socket) {
			relatives = append(relatives, pid)
		} else if up <= 1 {
			strangers = append(strangers, pid)
		}
	}
	return relatives, strangers
}

// Unpatched lists the processes that run the program's executable without any
// hcc, and have an older build than the patches of the program.
func (s *Session) Unpatched() []int {
	mods := slices.DeleteFunc(s.modules(), func(m *module) bool { return m.saved.IsZero() })
	if len(mods) == 0 {
		return nil
	}
	ps := look()
	relatives, strangers := s.siblings(ps)
	return slices.DeleteFunc(append(relatives, strangers...), func(pid int) bool {
		files := ps.mapped(pid)
		for f := range files {
			if attach.IsAgent(f) {
				return true // a fork, which has the patches from before it was made
			}
		}
		return !slices.ContainsFunc(mods, func(m *module) bool {
			file, replaced := ps.file(pid), false
			if m != s.exe {
				var has bool
				file, _ = filepath.EvalSymlinks(m.path)
				if replaced, has = files[file]; !has {
					return false
				}
			}
			fi, err := os.Stat(file)
			return replaced || err == nil && !fi.ModTime().After(m.saved)
		})
	})
}
