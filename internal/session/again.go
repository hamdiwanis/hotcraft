package session

import (
	"bufio"
	"cmp"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// disk is the program as it was built last, and what it was built from.
type disk struct {
	path    string
	version version
	image   *image.Image
	objects map[*unit]*obj.File
	locals  map[*unit]map[string]image.Sym // nil if its symbol table doesn't have the source
	rest    map[string]version             // files that hotcraft can't compile, and headers they may use
}

func openDisk(exe string) (*disk, error) {
	d := &disk{path: exe, version: versions([]string{exe})[exe], objects: map[*unit]*obj.File{}, locals: map[*unit]map[string]image.Sym{}}
	var err error
	d.image, err = image.Open(exe)
	return d, err
}

// watch notes the files whose change needs a build.
func (d *disk) watch(b *build, ignored func(string) bool) {
	files := append(slices.Collect(maps.Keys(b.foreign)), b.unread.files...)
	if len(b.unread.files) > 0 {
		for _, u := range b.units {
			files = append(files, u.deps...)
		}
	}
	d.rest = versions(slices.DeleteFunc(files, ignored))
	for f, v := range d.rest {
		if v.changed > d.version.changed {
			d.rest[f] = version{}
		}
	}
}

func (d *disk) current() bool { return versions([]string{d.path})[d.path] == d.version }

// ErrRebuilt means that the program on disk isn't the one that runs.
var ErrRebuilt = errors.New("the program on disk was built again")

// Again starts the program again, without a build: the executable it was
// started from, with the latest version of every source linked in before its
// own code runs. Until then the old process, if there is one, is left alone.
// Then stop has to end it. An error before that leaves everything as it was;
// a link.Restart says that the changes need a build.
func (s *Session) Again(args []string, stop func() error) error {
	units, err := s.sources()
	if err != nil {
		return err
	}
	if why := s.outside(); len(why) > 0 {
		return &link.Restart{Reasons: why}
	}
	if !s.disk.current() {
		return ErrRebuilt
	}
	n := &Session{tmp: s.tmp, settings: s.settings, prog: program(s.disk.image)}
	var parts []link.Unit
	n.prog.Unsure = s.prog.Unsure
	for _, u := range s.units {
		if s.prog.Unsure[u.Source] != nil {
			continue
		}
		locals(n.prog, s.disk.image, u.Source, s.disk.locals[u])
		n.prog.Baseline(u.Source, s.disk.objects[u])
		n.prog.Partial[u.Source] = s.prog.Partial[u.Source]
	}
	for _, u := range units {
		parts = append(parts, link.Unit{Source: u.Source, Built: s.disk.objects[u], Latest: u.last.file, Inlined: u.Optimised() != "", Keep: hooksOf(u, u.last.file)})
	}
	if err := n.launch(args, true); err != nil {
		return err
	}
	p, writes, err := n.whole(parts, s.disk)
	if err == nil && !s.disk.current() {
		err = ErrRebuilt
	}
	if err == nil {
		s.release()
		err = stop()
	}
	if err == nil {
		err = n.begin(p, writes)
	}
	if err != nil {
		n.Cmd.Process.Kill()
		<-n.Done
		n.disconnect()
		return err
	}
	s.Ahead = len(p.Redirects)+len(p.Writes) > 0
	n.equip() // if it fails, the program has ended again
	s.disconnect()
	s.Cmd, s.Conn, s.Done, s.pauser, s.fallback, s.sock, s.prog, s.patched, s.hooks = n.Cmd, n.Conn, n.Done, n.pauser, n.fallback, n.sock, n.prog, nil, n.hooks
	s.replaced = map[uint64]*replaced{}
	for _, r := range slices.Concat(p.Redirects, p.Startup) {
		if r.Name != "" {
			f := s.unit(r.Source).last
			f.file.Keep(f.debug)
			s.replaced[r.At] = &replaced{name: r.Name, source: r.Source, live: s.newBody(f.file, r.Source, r.Name, r.Is, nil, r.Body, r.ToSize), to: cmp.Or(r.To, r.At)}
		}
	}
	for _, u := range s.units {
		if s.prog.Unsure[u.Source] == nil {
			s.prog.Objects[u.Source] = u.last.file
		}
		u.types, u.debug, u.pending, u.with = u.last.types, u.last.debug, false, nil
	}
	return nil
}

// outside says which changes since the build only a build can bring.
func (s *Session) outside() []string {
	changed := map[string]bool{}
	for f, v := range versions(slices.Collect(maps.Keys(s.disk.rest))) {
		if v != s.disk.rest[f] {
			changed[f] = true
		}
	}
	r := unread{files: s.unread.files}
	r.saved(changed, s.units)
	return append(s.refused(changed), r.changes...)
}

// sources returns the units the program is linked from, compiled as they are
// now. Those that can't be matched with it are left out if they didn't change.
func (s *Session) sources() ([]*unit, error) {
	var out, late []*unit
	named := slices.ContainsFunc(s.units, func(u *unit) bool { return s.disk.locals[u] != nil })
	for _, u := range s.units {
		if s.prog.Unsure[u.Source] == nil && s.disk.locals[u] == nil && (named || !u.used) {
			continue
		}
		if out = append(out, u); !u.current() {
			late = append(late, u)
			u.pending = true // if there is no restart, the next save takes it
		}
	}
	if _, errs := s.compile(late); errors.Join(errs...) != nil {
		return nil, errors.Join(errs...)
	}
	if slices.ContainsFunc(late, func(u *unit) bool { return !u.current() }) {
		return nil, ErrStale
	}
	var reasons []string
	out = slices.DeleteFunc(out, func(u *unit) bool {
		unsure := s.prog.Unsure[u.Source]
		if unsure == nil {
			return false
		}
		if pairs, why := obj.Same(unsure.File, u.last.file); (why != "" || len(pairs) > 0) && !slices.Contains(reasons, unsure.Why) {
			reasons = append(reasons, unsure.Why)
		}
		return true
	})
	if len(reasons) > 0 {
		return nil, &link.Restart{Reasons: reasons}
	}
	return out, nil
}

// whole links the latest objects into the program, which is held, and writes
// everything that doesn't touch the program itself.
func (s *Session) whole(units []link.Unit, d *disk) (*link.Patch, []agent.Write, error) {
	parts, err := d.image.Parts()
	if err != nil {
		return nil, nil, err
	}
	h, err := s.held(parts, d.image)
	if err != nil {
		return nil, nil, err
	}
	p, err := s.prog.Whole(units, h)
	if err != nil {
		var re *link.Restart
		if errors.As(err, &re) {
			re.Reasons = demangle(re.Reasons)
		}
		return nil, nil, err
	}
	if len(p.Data) > 0 {
		if err := s.Conn.Write(p.DataAddr, p.Data, false); err != nil {
			return nil, nil, err
		}
	}
	if len(p.Code) > 0 {
		if err := s.Conn.Write(p.CodeAddr, p.Code, true); err != nil {
			return nil, nil, err
		}
	}
	if p.Unwind != 0 {
		if err := s.Conn.RegisterUnwind(p.Unwind, p.UnwindLen, p.CodeAddr); err != nil {
			return nil, nil, err
		}
	}
	var writes []agent.Write
	for _, w := range p.Writes {
		writes = append(writes, agent.Write{Addr: w.Addr, Prot: parts.Prot(w.Addr-s.Conn.Slide, s.Conn.Page), Data: w.Data})
	}
	return p, writes, nil
}

// begin puts the changes in place and lets the program go on.
func (s *Session) begin(p *link.Patch, writes []agent.Write) error {
	pairs := make([][2]uint64, len(p.Redirects))
	for i, r := range p.Redirects {
		pairs[i] = [2]uint64{r.At, r.To}
	}
	return s.Conn.Begin(pairs, writes)
}

// held describes the program that waits. The addresses are those in the
// process.
func (s *Session) held(parts *image.Parts, im *image.Image) (*link.Held, error) {
	c := s.Conn
	h := &link.Held{Exports: parts.Exports, Imports: parts.Imports, Read: c.Read, Exact: runtime.GOOS != "darwin"}
	for _, p := range parts.Code {
		h.Code = append(h.Code, link.Stretch{Name: p.Name, Addr: p.Addr + c.Slide, Bytes: p.Bytes})
	}
	for _, p := range parts.Data {
		b, err := c.Read(p.Addr+c.Slide, p.Size)
		if err != nil {
			return nil, err
		}
		h.Data = append(h.Data, link.Stretch{Name: p.Name, Addr: p.Addr + c.Slide, Bytes: b})
	}
	spare, err := c.Spare()
	if err != nil {
		return nil, err
	}
	h.Threads = link.Threads(spare)
	names := im.Names()
	for _, p := range parts.Startup {
		b, err := c.Read(p.Addr+c.Slide, p.Size)
		if err != nil {
			return nil, err
		}
		size := 8
		if parts.Offsets {
			size = 4
		}
		for ; len(b) >= size; b = b[size:] {
			at := c.Exe + uint64(binary.LittleEndian.Uint32(b))
			if !parts.Offsets {
				at = binary.LittleEndian.Uint64(b)
			}
			h.Startup = append(h.Startup, link.Entry{Addr: at, Name: names[at-c.Slide]})
		}
	}
	var libs map[string]bool
	h.Mentions = func(name string) (bool, error) {
		if libs == nil {
			var err error
			if libs, err = mentioned(int(c.PID), s.Cmd.Path); err != nil {
				return false, err
			}
		}
		return libs[name], nil
	}
	return h, nil
}

// mentioned returns all names that the shared libraries of a process define
// or refer to (Linux). macOS binds a library to other libraries by name, not
// to the program.
func mentioned(pid int, exe string) (map[string]bool, error) {
	out := map[string]bool{}
	if runtime.GOOS == "darwin" {
		return out, nil
	}
	f, err := os.Open(fmt.Sprintf("/proc/%d/maps", pid))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	main, err := os.Stat(exe)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for sc := bufio.NewScanner(f); sc.Scan(); {
		i := strings.IndexByte(sc.Text(), '/')
		if i < 0 || seen[sc.Text()[i:]] {
			continue
		}
		path := sc.Text()[i:]
		seen[path] = true
		if fi, err := os.Stat(path); err != nil || os.SameFile(fi, main) {
			continue
		}
		e, err := elf.Open(path)
		if err != nil {
			continue
		}
		syms, _ := e.DynamicSymbols()
		e.Close()
		for _, y := range syms {
			out[y.Name] = true
		}
	}
	return out, nil
}
