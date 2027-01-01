package attach

import (
	"bufio"
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

var (
	le       = binary.LittleEndian
	pageSize = uint64(os.Getpagesize())
)

// process is what can be seen of a program from outside.
type process struct {
	pid    int
	mem    *os.File
	entry  uint64             // where the program begins
	known  map[mapped]*module // all that were ever seen, to read their files only once
	files  int64              // how many bytes of them may still be read
	mods   []*module          // that are loaded now
	exe    *module
	libc   *module
	agents []*module // copies of hotcraft's agent that were loaded before
	stay   int       // how many of them aren't used again
}

type mapped struct {
	from uint64
	path string
}

// idle returns where an agent begins that is this library and that no hcc has
// used to change anything, and the variable that says so, or 0.
func (p *process) idle(lib []byte) (begin, variable uint64) {
	e, err := elf.NewFile(bytes.NewReader(lib))
	if err != nil {
		return 0, 0
	}
	syms, _ := e.DynamicSymbols()
	for _, m := range p.agents {
		for _, s := range syms {
			switch s.Name {
			case "hotcraft_attach":
				begin = m.base + s.Value
			case "hotcraft_idle":
				variable = m.base + s.Value
			}
		}
		var is [4]byte
		if begin == 0 || variable == 0 || !p.same(e, m.base) {
			continue
		}
		if _, err := p.mem.ReadAt(is[:], int64(variable)); err == nil && le.Uint32(is[:]) == 1 {
			return begin, variable
		}
	}
	return 0, 0
}

// same reports whether what a program doesn't write is there as in the file.
func (p *process) same(e *elf.File, base uint64) bool {
	for _, s := range e.Progs {
		if s.Type != elf.PT_LOAD || s.Flags&elf.PF_W != 0 {
			continue
		}
		file, there := make([]byte, s.Filesz), make([]byte, s.Filesz)
		if _, err := s.ReadAt(file, 0); err != nil {
			return false
		}
		if _, err := p.mem.ReadAt(there, int64(base+s.Vaddr)); err != nil || !bytes.Equal(file, there) {
			return false
		}
	}
	return true
}

// module is the program or one of its libraries.
type module struct {
	path     string
	from, to uint64
	base     uint64     // what to add to the addresses in the file
	unwind   uint64     // where its unwind tables are, or 0
	tail     uint64     // the end of its code, if some of the last page is left
	funcs    []function // that it exports
	// A thread inside it may hold a lock that loading the agent needs: it has
	// malloc, starts threads or loads libraries, or nothing is known about it.
	core bool
}

type function struct {
	from, to uint64
	name     string
	old      bool // kept for programs that were built long ago
}

// errUnread means that something was loaded whose file hcc hasn't read yet.
var errUnread = errors.New("the program is loading a library")

var errNoLibrary = errors.New("the program's C library isn't known, or its file was replaced since the program started. Start the program again")

func openProcess(pid int) (*process, error) {
	p := &process{pid: pid, known: map[mapped]*module{}, files: 256 << 20}
	for end := time.Now().Add(time.Second); p.entry == 0; time.Sleep(time.Millisecond) {
		aux, err := os.ReadFile(p.proc("auxv"))
		if err != nil {
			return nil, err
		}
		for ; len(aux) >= 16; aux = aux[16:] {
			if le.Uint64(aux) == 9 { // AT_ENTRY
				p.entry = le.Uint64(aux[8:])
			}
		}
		if time.Now().After(end) {
			return nil, errors.New("it isn't a 64-bit program, or it hasn't begun yet")
		}
	}
	var err error
	p.mem, err = os.Open(p.proc("mem"))
	return p, err
}

func (p *process) proc(name string) string { return pause.Proc(p.pid, name) }

// learn reads the files of what is loaded. That can take any time: a file can
// be on a network, or come from the program itself. So the program may not
// stand still meanwhile, and ctx can end the wait.
func (p *process) learn(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.look(true) // what is missing shows when the program stands still
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// look finds out what is loaded. It opens no files unless read is set.
func (p *process) look(read bool) error {
	b, err := os.ReadFile(p.proc("maps"))
	if err != nil {
		return err
	}
	p.mods, p.agents, p.exe, p.libc = nil, nil, nil, nil
	for l := range strings.Lines(string(b)) {
		f := strings.SplitN(l, " ", 6) // range, permissions, offset, device, file number, path
		if len(f) < 6 || strings.Trim(f[2], "0") != "" || f[1][0] != 'r' {
			continue
		}
		var from uint64
		fmt.Sscanf(f[0], "%x-", &from)
		path := strings.TrimSpace(f[5])
		if path == "" || path[0] == '[' && path != "[vdso]" || len(p.mods) > 0 && from < p.mods[len(p.mods)-1].to {
			continue
		}
		m := p.known[mapped{from, path}]
		if m == nil {
			var page []byte
			if m, page = p.read(from, path); m == nil {
				continue
			} else if !read {
				return errUnread
			}
			p.names(m, page)
			p.known[mapped{from, path}] = m
		}
		p.mods = append(p.mods, m)
		if strings.HasPrefix(path, "/memfd:"+agentName) {
			p.agents = append(p.agents, m)
		}
		if p.entry >= m.from && p.entry < m.to {
			p.exe = m
		}
		if m.find("__libc_start_main") != 0 {
			p.libc = m
		}
	}
	if p.exe == nil {
		return errors.New("the program can't be found in its own memory")
	}
	if p.libc == nil {
		return errNoLibrary
	}
	return nil
}

// read reads what a module has at its beginning, or returns nil if there is
// none at an address.
func (p *process) read(from uint64, path string) (m *module, page []byte) {
	page = make([]byte, 4096)
	var h elf.Header64
	if _, err := p.mem.ReadAt(page, int64(from)); err != nil || string(page[:4]) != elf.ELFMAG {
		return nil, nil
	}
	if _, err := binary.Decode(page, le, &h); err != nil || h.Ident[elf.EI_CLASS] != byte(elf.ELFCLASS64) {
		return nil, nil
	}
	progs := make([]elf.Prog64, h.Phnum)
	if binary.Read(io.NewSectionReader(p.mem, int64(from+h.Phoff), 1<<16), le, progs) != nil {
		return nil, nil
	}
	m = &module{path: path, from: from, base: from}
	first := true
	for _, s := range progs {
		if elf.ProgType(s.Type) == elf.PT_LOAD {
			if first {
				m.base, first = from-s.Vaddr&^(pageSize-1), false
			}
			end := m.base + s.Vaddr + s.Memsz
			m.to = max(m.to, end)
			if s.Flags&uint32(elf.PF_X|elf.PF_W) == uint32(elf.PF_X) && -end&(pageSize-1) >= pause.StubRoom {
				m.tail = end
			}
		}
	}
	for _, s := range progs {
		if elf.ProgType(s.Type) == elf.PT_GNU_EH_FRAME {
			m.unwind = m.base + s.Vaddr
		}
	}
	return m, page
}

// names finds out what a module has, by its functions' names.
func (p *process) names(m *module, page []byte) {
	m.core = !p.exports(m, page) && m.path != "[vdso]"
	for _, n := range []string{"malloc", "pthread_create", "dlopen", "__tls_get_addr", "__libc_start_main"} {
		m.core = m.core || m.find(n) != 0
	}
}

// exports reads the names of a module's functions, if its file is still the one
// that was loaded.
func (p *process) exports(m *module, page []byte) bool {
	path := p.proc("root") + m.path
	if obj.Regular(path) != nil {
		return false
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) // it may be a pipe by now
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, len(page))
	if n, _ := io.ReadFull(f, b); !bytes.Equal(b[:n], page[:n]) {
		return false
	}
	e, err := elf.NewFile(&limited{f, &p.files})
	if err != nil {
		return false
	}
	syms, _ := e.DynamicSymbols()
	for _, s := range syms {
		if elf.ST_TYPE(s.Info) == elf.STT_FUNC && s.Section != elf.SHN_UNDEF {
			at := m.base + s.Value
			m.funcs = append(m.funcs, function{at, at + max(s.Size, 1), s.Name, s.VersionIndex.IsHidden()})
		}
	}
	sort.Slice(m.funcs, func(i, j int) bool { return m.funcs[i].from < m.funcs[j].from })
	return true
}

// limited is a file that ends when too much was read: it may say that it is
// larger than all memory.
type limited struct {
	io.ReaderAt
	left *int64
}

func (l *limited) ReadAt(b []byte, at int64) (int, error) {
	if *l.left -= int64(len(b)); *l.left < 0 {
		return 0, io.ErrUnexpectedEOF
	}
	return l.ReaderAt.ReadAt(b, at)
}

// find returns the address of a function, or 0.
func (m *module) find(name string) uint64 {
	for _, f := range m.funcs {
		if f.name == name && !f.old {
			return f.from
		}
	}
	return 0
}

// names returns what the function at an address is called.
func (m *module) names(pc uint64) (out []string) {
	i := sort.Search(len(m.funcs), func(i int) bool { return m.funcs[i].from > pc })
	for i--; i >= 0 && m.funcs[i].to > pc; i-- {
		out = append(out, m.funcs[i].name)
	}
	return out
}

// find returns the address of a function as a call from the program would find
// it: another library may stand in for the C library's.
func (p *process) find(names ...string) uint64 {
	for _, n := range names {
		order := append([]*module{p.exe}, p.mods...)
		for _, m := range append(slices.DeleteFunc(order, func(m *module) bool { return m == p.libc }), p.libc) {
			if m != nil {
				if at := m.find(n); at != 0 {
					return at
				}
			}
		}
	}
	return 0
}

func (p *process) module(pc uint64) *module {
	for _, m := range p.mods {
		if pc >= m.from && pc < m.to {
			return m
		}
	}
	return nil
}

// unused returns the address of some code that belongs to no function: what is
// left of the last page of a module's code.
func (p *process) unused() uint64 {
	for _, m := range p.mods {
		if m.tail != 0 && m.path != "[vdso]" {
			return -(-m.tail &^ (pageSize - 1)) - pause.StubRoom
		}
	}
	return 0
}

// status returns a line of a process's or thread's status, or "".
func status(path, name string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if v, ok := strings.CutPrefix(sc.Text(), name+":"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
