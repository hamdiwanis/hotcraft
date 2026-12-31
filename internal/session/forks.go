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
	"github.com/hamdiwanis/hotcraft/internal/pause"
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

// origin says from which files a part of the program was made.
type origin struct {
	source string
	exe    bool // it is in the program itself, not in a library
	away   bool // the program hasn't loaded it
	made   map[string]version
}

// origins returns those of what the program has with a save of units.
func (s *Session) origins(units []*unit) []origin {
	var out []origin
	for _, m := range s.modules() {
		for _, p := range m.parts {
			is := s.due(p, units).made
			if is == nil && slices.Contains(units, p.unit) {
				is = versions(p.unit.files())
			}
			out = append(out, origin{p.unit.Source, m == s.exe, false, is})
		}
	}
	for _, u := range s.units {
		if u.lib && !s.part(u) {
			is := u.live()
			if s.still || slices.Contains(units, u) {
				is = u.last
			}
			out = append(out, origin{u.Source, false, true, is.made})
		}
	}
	return out
}

// comparing returns what finds the libraries of forks that were built from
// other versions of files than the program's code. fits is only about files
// that both have, and old is about all of them.
func (s *Session) comparing(from []origin) (fits, old func(agent.Loaded) error) {
	entries, used := s.entries, map[string][][]string{}
	for _, u := range s.units {
		lists := [][]string{{u.Source}, u.deps}
		for _, c := range u.past {
			lists = append(lists, c.deps)
		}
		used[u.key] = lists
	}
	find := func(l agent.Loaded, all bool) error {
		if system(l.Path) {
			return nil
		}
		in := s.brought.sources(entries, l)
		if len(in) == 0 {
			return nil
		}
		now, only := map[string]version{}, map[string]string{} // the one library source that has a file
		for _, o := range from {
			if o.away && !all {
				continue
			}
			for f, is := range o.made {
				if _, ok := now[f]; !ok && !o.exe {
					only[f] = o.source
				} else if o.exe || only[f] != o.source {
					only[f] = ""
				}
				now[f] = is
			}
		}
		v, scan := s.view(), compdb.Scan{Read: func(path string) []byte {
			text, _ := os.ReadFile(path)
			return text
		}}
		for _, e := range in {
			built := int64(l.ModifiedAt)
			if fi, err := os.Stat(e.Made()); err == nil {
				built = min(built, fi.ModTime().UnixNano())
			}
			lists := used[e.Key()]
			if lists == nil {
				files, _ := scan.Headers(&e)
				lists = [][]string{{e.Source}, files}
			}
			files := slices.Concat(lists...)
			slices.Sort(files)
			for _, f := range v.named(slices.Compact(files), now) {
				if is, ok := now[f]; ok && (all || only[f] != e.Source) && !v.had(f, built, is) {
					return fmt.Errorf("it loaded %s itself, which was built with another %s", filepath.Base(l.Path), filepath.Base(f))
				}
			}
		}
		return nil
	}
	fits = func(l agent.Loaded) error { return find(l, false) }
	old = func(l agent.Loaded) error { return find(l, true) }
	return fits, old
}

// had reports whether a file had the text of a version at a time.
func (v *view) had(path string, at int64, is version) bool {
	sum, ok := v.sum(path, is)
	if was, known := texts.at(path, at); known {
		return ok && was == sum
	}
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
	lost := lasting(func() []int {
		n, behind = forks.Settle(s.since)
		met := forks.PIDs()
		lost, _ := s.siblings(look())
		return slices.DeleteFunc(lost, func(pid int) bool { return met[pid] || s.shares(pid, met) })
	})
	for _, pid := range lost {
		behind = append(behind, agent.Behind{PID: pid, Why: "it isn't connected to hcc"})
	}
	return n, behind
}

// shares reports whether a process has the memory of the program or of one of its
// forks, and so the patch.
func (s *Session) shares(pid int, forks map[int]bool) bool {
	is := func(with int) bool {
		is, sure := pause.Shares(with, pid)
		return is && sure
	}
	return is(int(s.Conn.PID)) || slices.ContainsFunc(slices.Collect(maps.Keys(forks)), is)
}

// lasting returns the processes that every look finds. Forks connect in a
// moment, and those that come later have the patch.
func lasting(look func() []int) []int {
	out := look()
	for try := 1; try < 5 && len(out) > 0; try++ {
		time.Sleep(20 * time.Millisecond)
		now := look()
		out = slices.DeleteFunc(out, func(pid int) bool { return !slices.Contains(now, pid) })
	}
	return out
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
	met := s.visit.at.met()
	for _, pid := range ps.all() {
		if pid == program || met[pid] || filepath.Base(ps.name(pid)) != name || ps.exe(pid) != own {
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
