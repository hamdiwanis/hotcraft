package session

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/debug"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/private"
)

// naming is how tools that look at the program find the names of patched
// functions (Linux). A patch works without them.
type naming struct {
	asked bool
	files bool           // the program has a sanitizer, which looks for names in files
	text  []byte         // what perf's maps have
	maps  map[uint64]int // by process: how much of it is there, or -1 if there is no map
	why   []string       // there are none
}

func (s *Session) sanitized() (bool, error) {
	if s.naming.asked || runtime.GOOS != "linux" {
		return s.naming.files, nil
	}
	at, err := s.Conn.Dlsym("__sanitizer_symbolize_pc")
	s.naming.asked, s.naming.files = err == nil, at != 0
	return at != 0, err
}

// Untold says why tools can't tell the names of patched functions, once.
func (s *Session) Untold() []string {
	why := s.naming.why
	s.naming.why = nil
	return why
}

// fromFile takes the memory for a patch from a file with the names of its
// functions.
func (s *Session) fromFile(p *link.Patch) error {
	if filters("self") != filters(strconv.FormatUint(s.Conn.PID, 10)) {
		return errors.New("the program restricts its own system calls (seccomp)")
	}
	dir, err := os.MkdirTemp(s.tmp, "c")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, label(p))
	if err := os.WriteFile(path, debug.Names(p, s.Conn.Page), 0o600); err != nil {
		return err
	}
	return s.Conn.File(p.CodeAddr, uint64(len(p.Code)), s.Conn.Page, path)
}

// filters describes the system calls that a process has forbidden itself.
// Some filters end a program that opens a file.
func filters(pid string) string {
	b, _ := os.ReadFile("/proc/" + pid + "/status")
	_, s, _ := strings.Cut(string(b), "\nSeccomp")
	s, _, _ = strings.Cut(s, "\nSpec")
	return s
}

// label is all that gcc's sanitizers show of a patched function.
func label(p *link.Patch) string {
	names, fns := p.Names(), debug.Functions(p)
	if len(names) == 0 && len(fns) == 0 {
		return "patch"
	} else if len(names) == 0 {
		names = []string{fns[0].Name}
	}
	name := strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`/\"`, r) {
			return '_'
		}
		return r
	}, demangle(names[:1])[0])
	if len(name) > 100 {
		name = strings.ToValidUTF8(name[:100], "") + "…"
	}
	if len(fns) > 1 {
		name += fmt.Sprintf(" and %d more", len(fns)-1)
	}
	return name
}

// perfMaps is where perf looks for the names of functions in memory that
// comes from no file. JIT compilers write such maps too.
var perfMaps = "/tmp"

func mapName(pid uint64) string { return fmt.Sprintf("perf-%d.map", pid) }

// writeMap brings a process's map up to date. The session's folder has a copy,
// which tells whether the map is still hotcraft's own.
func (s *Session) writeMap(pid uint64) error {
	path, there := filepath.Join(perfMaps, mapName(pid)), s.naming.maps[pid]
	var f *os.File
	var err error
	if there > 0 {
		if f = openMap(path, s.naming.text[:there]); f == nil {
			return fmt.Errorf("something else writes %s", path)
		}
	} else if f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600); err != nil {
		return err
	}
	defer f.Close()
	more, copied := s.naming.text[there:], filepath.Join(s.tmp, mapName(pid))
	if missing(copied) { // the folder is a new one
		err = extend(copied, s.naming.text)
	} else {
		err = extend(copied, more)
	}
	if err == nil && there == 0 {
		err = give(f, pid)
	}
	if err == nil {
		_, err = f.Write(more)
	}
	if err != nil {
		os.Remove(path)
		return err
	}
	s.naming.maps[pid] = len(s.naming.text)
	return nil
}

// extend adds to the copy, which is never shorter than the map: hcc can be
// killed at any moment.
func extend(path string, text []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	return errors.Join(err, f.Close())
}

// give makes a file belong to the user that a process runs as: perf takes no
// others.
func give(f *os.File, pid uint64) error {
	if os.Geteuid() != 0 {
		return nil
	}
	st, err := os.Stat(fmt.Sprintf("/proc/%d", pid))
	if err != nil {
		return err
	}
	of := st.Sys().(*syscall.Stat_t)
	return f.Chown(int(of.Uid), int(of.Gid))
}

// openMap opens a map to add to it if it has nothing but the text, or a part of
// that. Anybody can put something else there.
func openMap(path string, text []byte) *os.File {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	if st, err := f.Stat(); err == nil && st.Mode().IsRegular() && st.Sys().(*syscall.Stat_t).Nlink == 1 {
		if b, err := io.ReadAll(io.LimitReader(f, int64(len(text))+1)); err == nil && len(b) > 0 && bytes.HasPrefix(text, b) {
			return f
		}
	}
	f.Close()
	return nil
}

// dropMaps removes the maps that a session's folder has a copy of.
func dropMaps(dir string) {
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() || private.Owner(st) != os.Geteuid() {
		return
	}
	copies, _ := filepath.Glob(filepath.Join(dir, "perf-*.map"))
	for _, c := range copies {
		dropMap(c)
	}
}

func dropMap(copied string) {
	text, err := os.ReadFile(copied)
	if err != nil {
		return
	}
	path := filepath.Join(perfMaps, filepath.Base(copied))
	if f := openMap(path, text); f != nil {
		f.Close()
		os.Remove(path)
	}
	os.Remove(copied)
}

// unname removes this program's maps.
func (s *Session) unname() {
	for pid := range s.naming.maps {
		dropMap(filepath.Join(s.tmp, mapName(pid)))
	}
	s.naming = naming{}
}

func (s *Session) nameForPerf(p *link.Patch) {
	fns := debug.Functions(p)
	if runtime.GOOS != "linux" || s.naming.files || len(fns) == 0 {
		return
	}
	var names []string
	for _, f := range fns {
		names = append(names, f.Name)
	}
	for i, n := range demangle(names) {
		s.naming.text = fmt.Appendf(s.naming.text, "%x %x %s\n", fns[i].Addr, fns[i].Size, n)
	}
	s.mapFor(s.Conn.PID)
}

// nameForks gives the program's forks maps too: they have its patches, at the
// same addresses.
func (s *Session) nameForks() {
	if len(s.naming.text) == 0 {
		return
	}
	forks := s.Conn.Forks.PIDs()
	for pid := range s.naming.maps {
		if pid != s.Conn.PID && !forks[int(pid)] {
			dropMap(filepath.Join(s.tmp, mapName(pid)))
			delete(s.naming.maps, pid)
		}
	}
	for pid := range forks {
		s.mapFor(uint64(pid))
	}
}

func (s *Session) mapFor(pid uint64) {
	if s.naming.maps == nil {
		s.naming.maps = map[uint64]int{}
	}
	if s.naming.maps[pid] < 0 {
		return
	}
	if err := s.writeMap(pid); err != nil {
		s.naming.maps[pid] = -1
		s.naming.why = append(s.naming.why, "perf won't know the names of patched functions: "+err.Error())
	}
}

// nameForReports comes before the code is written. An error means that the
// program is gone.
func (s *Session) nameForReports(p *link.Patch) error {
	if with, err := s.sanitized(); err != nil || !with {
		return err
	}
	err := s.fromFile(p)
	if err == nil || errors.Is(err, agent.ErrGone) {
		return err
	}
	s.naming.files = false
	s.naming.why = append(s.naming.why, "sanitizer reports won't have the names of patched functions: "+err.Error())
	return nil
}
