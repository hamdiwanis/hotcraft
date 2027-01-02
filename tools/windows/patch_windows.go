package main

import (
	"debug/pe"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// program is a running program whose functions can be replaced.
type program struct {
	*process
	image    uint64
	sections []uint32 // where each begins
	tls      uint64   // where the first values of thread-local variables are
	known    map[string]uint64
	folded   map[uint64]int // how many functions are at an address
	exports  map[string]uint64
	local    map[string]map[string]uint64 // by source, what only that file can use
	pool     uint64
	free     uint64
}

const poolSize = 16 << 20

func attach(pid uint32) (*program, error) {
	p, err := open(pid)
	if err != nil {
		return nil, err
	}
	list, err := p.modules()
	if err != nil {
		return nil, err
	}
	g := &program{process: p, image: list[0].base, known: map[string]uint64{}, folded: map[uint64]int{}, exports: map[string]uint64{}, local: map[string]map[string]uint64{}}
	f, err := pe.Open(list[0].path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	for _, s := range f.Sections {
		g.sections = append(g.sections, s.VirtualAddress)
		if s.Name == ".tls" {
			g.tls = g.image + uint64(s.VirtualAddress)
		}
	}
	places, err := publics(strings.TrimSuffix(list[0].path, filepath.Ext(list[0].path)) + ".pdb")
	if err != nil {
		return nil, err
	}
	for name, at := range places {
		if at.section > 0 && int(at.section) <= len(g.sections) {
			g.known[name] = g.image + uint64(g.sections[at.section-1]) + uint64(at.off)
			g.folded[g.known[name]]++
		}
	}
	for _, m := range list[1:] {
		if err := g.readExports(m); err != nil {
			return nil, err
		}
	}
	if g.pool, err = p.near(g.image, poolSize); err != nil {
		return nil, err
	}
	p.call, g.free = g.pool, g.pool+4096
	return g, p.write(p.call, calling)
}

// readExports reads from memory what a library offers to others.
func (g *program) readExports(m module) error {
	head, err := g.read(m.base, 4096)
	if err != nil {
		return err
	}
	directory := le.Uint32(head[0x3c:]) + 24 + 112
	at, size := le.Uint32(head[directory:]), le.Uint32(head[directory+4:])
	if size == 0 {
		return nil
	}
	b, err := g.read(m.base+uint64(at), int(size))
	if err != nil {
		return err
	}
	functions, names, numbers := le.Uint32(b[28:])-at, le.Uint32(b[32:])-at, le.Uint32(b[36:])-at
	for i := range le.Uint32(b[24:]) {
		name, _, _ := strings.Cut(string(b[le.Uint32(b[names+4*i:])-at:]), "\x00")
		to := le.Uint32(b[functions+4*uint32(le.Uint16(b[numbers+2*i:])):])
		if to >= at && to < at+size {
			continue // another library has it
		}
		if g.exports[name] == 0 {
			g.exports[name] = m.base + uint64(to)
		}
	}
	return nil
}

// learn reads a source file as the program was built from it. It finds out from the program's own code where the variables and functions are that only one
// file can use: the object file says which one each place in the code belongs to.
func (g *program) learn(source string, o *object) error {
	local := map[string]uint64{}
	fns := o.named(true)
	done := map[*piece]bool{}
	for more := true; more; {
		more = false
		for name, fn := range fns {
			at := g.where(local, fn.names[0])
			if done[fn] || at == 0 {
				continue
			}
			done[fn], more = true, true
			code, err := g.read(at, fn.size)
			if err != nil {
				return err
			}
			plain := slices.Clone(code)
			for _, r := range fn.relocs {
				n := uint32(4)
				if r.kind == abs64 {
					n = 8
				}
				copy(plain[r.at:r.at+n], fn.data[r.at:])
			}
			if string(plain) != string(fn.data) {
				return fmt.Errorf("the program has other code for %s than this object file", name)
			}
			for _, r := range fn.relocs {
				if r.to.part() || !r.to.local && g.known[r.to.name] != 0 {
					continue
				}
				value, add := int32(le.Uint32(code[r.at:])), int32(le.Uint32(fn.data[r.at:]))
				var to uint64
				switch {
				case r.kind == inSection:
					to = g.tls + uint64(uint32(value-add))
				case r.kind >= relative && r.kind < section:
					to = at + uint64(r.at) + uint64(4+r.kind-relative) + uint64(int64(value)-int64(add))
				default:
					continue
				}
				if r.to.in != nil && r.to.in.flags&isCode != 0 {
					to = g.follow(to)
				}
				if was := local[r.to.name]; was != 0 && was != to {
					return fmt.Errorf("%s seems to be at two places", r.to.name)
				}
				local[r.to.name] = to
			}
		}
	}
	for name, fn := range fns {
		if at := local[name]; at != 0 && fn.names[0].local {
			g.folded[at]++
		}
	}
	g.local[source] = local
	return nil
}

// follow goes past a jump in the table that incremental linking puts between a call and its function.
func (g *program) follow(at uint64) uint64 {
	if b, err := g.read(at, 5); err == nil && b[0] == 0xe9 {
		if to := at + 5 + uint64(int64(int32(le.Uint32(b[1:])))); to < g.pool || to >= g.pool+poolSize {
			return to
		}
	}
	return at
}

func (g *program) where(local map[string]uint64, s *symbol) uint64 {
	if s.local {
		return local[s.name]
	}
	return g.known[s.name]
}

type linker struct {
	*program
	local  map[string]uint64
	placed map[*piece]uint64
	queue  []*piece
	slots  map[string]uint64 // pointers to functions of libraries
	tables []uint64
	taken  []uint64 // functions of the program whose address the new code may hand on
	memory []byte   // what goes to start
	start  uint64
	is     *object
}

func (l *linker) room(size int, align uint64) (at uint64, b []byte) {
	at = (l.start + uint64(len(l.memory)) + align - 1) &^ (align - 1)
	l.memory = append(l.memory, make([]byte, int(at-l.start)+size-len(l.memory))...)
	return at, l.memory[at-l.start:]
}

func (l *linker) place(p *piece) uint64 {
	if at := l.placed[p]; at != 0 {
		return at
	}
	at, b := l.room(p.size, max(p.align, 16))
	copy(b, p.data)
	l.placed[p] = at
	l.queue = append(l.queue, p)
	return at
}

// find returns the address of a symbol. What the program has keeps its place, so its value stays.
func (l *linker) find(s *symbol) (uint64, error) {
	if s.part() {
		return l.place(s.in) + uint64(s.off), nil
	}
	if s.name == "_CxxThrowException" {
		return l.thrower()
	}
	if s.local {
		if at := l.local[s.name]; at != 0 {
			return at, nil
		}
	} else if at := l.known[s.name]; at != 0 {
		return at, nil
	}
	if s.in != nil {
		if strings.HasPrefix(s.in.name, ".tls") {
			return 0, fmt.Errorf("%s is a new thread-local variable", s.name)
		}
		return l.place(s.in) + uint64(s.off), nil
	}
	if s.other != nil {
		return l.find(s.other)
	}
	name, pointer := strings.CutPrefix(s.name, "__imp_")
	to := l.exports[name]
	if to == 0 {
		return 0, fmt.Errorf("neither the program nor its libraries have %s", name)
	}
	slot := l.slots[name]
	if slot == 0 {
		var b []byte
		slot, b = l.room(16, 16)
		le.PutUint64(b, to)
		copy(b[8:], []byte{0xff, 0x25, 0xf2, 0xff, 0xff, 0xff}) // jmp [rip-14]
		l.slots[name] = slot
	}
	if pointer {
		return slot, nil
	}
	return slot + 8, nil
}

// thrower returns what stands in for _CxxThrowException. Microsoft's asks Windows which file the
// description of the type is in, and new code is in none.
func (l *linker) thrower() (uint64, error) {
	raise := l.exports["RaiseException"]
	if raise == 0 {
		return 0, errors.New("the program has no RaiseException")
	}
	if at := l.slots["thrower"]; at != 0 {
		return at, nil
	}
	code := []byte{
		0x48, 0x83, 0xec, 0x48, // sub  rsp, 72
		0x48, 0xc7, 0x44, 0x24, 0x20, 0x20, 0x05, 0x93, 0x19, // mov  qword [rsp+32], 0x19930520
		0x48, 0x89, 0x4c, 0x24, 0x28, // mov  [rsp+40], rcx: the object
		0x48, 0x89, 0x54, 0x24, 0x30, // mov  [rsp+48], rdx: its type
		0x48, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, // mov  rax, the program's file
		0x48, 0x89, 0x44, 0x24, 0x38, // mov  [rsp+56], rax
		0xb9, 0x63, 0x73, 0x6d, 0xe0, // mov  ecx, 0xe06d7363
		0xba, 1, 0, 0, 0, // mov  edx, 1: it can't be continued
		0x41, 0xb8, 4, 0, 0, 0, // mov  r8d, 4
		0x4c, 0x8d, 0x4c, 0x24, 0x20, // lea  r9, [rsp+32]
		0x48, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, // mov  rax, RaiseException
		0xff, 0xd0, // call rax
		0xcc,
	}
	le.PutUint64(code[25:], l.image)
	le.PutUint64(code[61:], raise)
	at, b := l.room(len(code), 16)
	copy(b, code)
	how, b := l.room(8, 4)
	copy(b, []byte{1, 4, 1, 0, 4, 0x82}) // after 4 bytes, the stack has 72 more
	table, b := l.room(12, 4)
	for i, v := range []uint64{at, at + uint64(len(code)), how} {
		le.PutUint32(b[4*i:], uint32(v-l.image))
	}
	l.tables = append(l.tables, table)
	l.slots["thrower"] = at
	return at, nil
}

func (l *linker) link() error {
	for len(l.queue) > 0 {
		p := l.queue[0]
		l.queue = l.queue[1:]
		at := l.placed[p]
		if p.flags&isCode != 0 {
			for _, u := range l.is.unwinding(p) {
				l.tables = append(l.tables, l.place(u))
			}
		}
		for _, r := range p.relocs {
			to, err := l.find(r.to)
			if err != nil {
				return err
			}
			if at := l.placed[r.to.in]; at != 0 && p.unwinds() {
				to = at + uint64(r.to.off) // these tables are about the new code, not about the function of that name
			}
			here := at + uint64(r.at)
			b := l.memory[here-l.start:]
			if r.to.code && !r.to.part() && to%16 == 0 && (to < l.pool || to >= l.pool+poolSize) && !slices.Contains(l.taken, to) {
				l.taken = append(l.taken, to)
			}
			switch add := int64(int32(le.Uint32(b))); {
			case r.kind == abs64:
				le.PutUint64(b, to+le.Uint64(b))
			case r.kind == fromImage:
				le.PutUint32(b, uint32(int64(to-l.image)+add))
			case r.kind == inSection:
				le.PutUint32(b, uint32(int64(to-l.tls)+add))
			case r.kind >= relative && r.kind < section:
				v := int64(to) + add - int64(here+4+uint64(r.kind-relative))
				if v != int64(int32(v)) {
					return fmt.Errorf("%s is out of reach", r.to.name)
				}
				le.PutUint32(b, uint32(v))
			default:
				return fmt.Errorf("a relocation of the unknown kind %d", r.kind)
			}
		}
	}
	return nil
}

// patch replaces the functions that differ between two object files of a source. It returns their
// names and how long the program stood still.
func (g *program) patch(source string, was, is *object) ([]string, time.Duration, error) {
	names, err := changed(was, is)
	if err != nil || len(names) == 0 {
		return nil, 0, err
	}
	local := g.local[source]
	l := &linker{program: g, local: local, placed: map[*piece]uint64{}, slots: map[string]uint64{}, start: g.free, is: is}
	before, after := was.named(true), is.named(true)
	from, to := make([]uint64, len(names)), make([]uint64, len(names))
	for i, name := range names {
		if from[i] = g.where(local, before[name].names[0]); from[i] == 0 {
			return nil, 0, fmt.Errorf("where %s is in the program isn't known", name)
		}
		if g.folded[from[i]] > 1 {
			return nil, 0, fmt.Errorf("the linker made one function of %s and another one", name)
		}
		if before[name].size < 5 {
			return nil, 0, fmt.Errorf("%s has no room for a jump", name)
		}
		to[i] = l.place(after[name])
	}
	if err := l.link(); err != nil {
		return nil, 0, err
	}
	if g.guarded() {
		if err := g.allow(l.taken); err != nil {
			return nil, 0, err
		}
	}
	argument, _ := l.room(48, 16)
	if l.start+uint64(len(l.memory)) > g.pool+poolSize {
		return nil, 0, errors.New("the memory for new code is full")
	}
	if err := g.write(l.start, l.memory); err != nil {
		return nil, 0, err
	}
	g.free = (l.start + uint64(len(l.memory)) + 15) &^ 15
	for _, t := range l.tables {
		if ok, err := g.run(argument, g.exports["RtlAddFunctionTable"], t, 1, g.image); err != nil || ok&0xff == 0 {
			return nil, 0, fmt.Errorf("RtlAddFunctionTable: %d, %v", ok, err)
		}
	}
	stood, err := g.redirect(from, to)
	if err != nil {
		return nil, 0, err
	}
	for p, at := range l.placed {
		for _, s := range p.names { // the next change finds what is new, as the program's own
			if s.part() {
				continue
			} else if s.local && local[s.name] == 0 {
				local[s.name] = at + uint64(s.off)
			} else if !s.local && g.known[s.name] == 0 {
				g.known[s.name] = at + uint64(s.off)
			}
		}
	}
	return names, stood, nil
}

func (g *program) redirect(from, to []uint64) (time.Duration, error) {
	for range 100 {
		_, began := since(0)
		threads, goOn, err := g.stop()
		inside := slices.ContainsFunc(threads, func(at uint64) bool {
			return slices.ContainsFunc(from, func(f uint64) bool { return at > f && at < f+5 })
		})
		if err == nil && !inside {
			for i := range from {
				jump := []byte{0xe9, 0, 0, 0, 0}
				le.PutUint32(jump[1:], uint32(to[i]-from[i]-5))
				if err = g.write(from[i], jump); err != nil {
					break
				}
			}
		}
		goOn()
		if err != nil || !inside {
			stood, _ := since(began)
			return stood, err
		}
		time.Sleep(time.Millisecond)
	}
	return 0, errors.New("a thread is always at the start of a changed function")
}
