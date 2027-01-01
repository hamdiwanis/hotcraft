package partial

import (
	"bytes"
	"cmp"
	"debug/elf"
	"debug/macho"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mac"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

type symbols struct {
	defs  map[string]bool // true if another definition may replace it
	needs []string

	// What code that runs at startup or at the end uses.
	calls, shares []string // of other files, and of any file that uses it, as inline variables
	sets          []string // symbols for the start of its sections, across all files
	wild          bool     // it calls through a pointer then, so it may use more
}

var le = binary.LittleEndian

func read(path string, startup bool) (*symbols, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c *code
	switch {
	case bytes.HasPrefix(b, []byte("\x7fELF")):
		c, err = readELF(b, startup)
	case bytes.HasPrefix(b, []byte("\xcf\xfa\xed\xfe")):
		c, err = readMachO(b, startup)
	default:
		err = errors.New("not an ELF or Mach-O object (is -flto on?)")
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if startup {
		c.follow()
	}
	return &c.symbols, nil
}

type code struct {
	symbols
	funcs map[int][]function // by section, in the order of their addresses
	refs  map[int][]ref      // by section, in the order of their places
	text  map[int][]byte
	start []place // the functions that run at startup
	arm   bool
}

type place struct {
	section int
	at      uint64
}

type function struct {
	from, to uint64
	name     string
}

type ref struct {
	at     uint64
	call   bool
	name   string // if another file defines it
	shared string // if any file that uses it does
	target place  // if it's in this file
}

// follow goes through what startup code calls. A function whose address it only takes is the body of a test.
func (c *code) follow() {
	seen := map[place]bool{}
	for todo := c.start; len(todo) > 0; {
		p := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		f, ok := c.function(p)
		if !ok || seen[place{p.section, f.from}] {
			continue
		}
		seen[place{p.section, f.from}] = true
		placed := map[uint64]bool{}
		var taken []place // functions whose address is an argument of the next call
		for _, r := range c.refs[p.section] {
			if r.at < f.from || r.at >= f.to {
				continue
			}
			placed[r.at] = true
			c.use(r)
			switch {
			case !r.call:
				taken = append(taken, r.target)
				continue
			case strings.HasSuffix(r.name, "_cxa_atexit"): // a destructor runs at the end
				todo = append(todo, taken...)
			case r.name == "":
				todo = append(todo, r.target)
			}
			taken = nil
		}
		calls, wild := c.direct(p.section, f, placed)
		for _, to := range calls {
			todo = append(todo, place{p.section, to})
		}
		if wild && !slices.ContainsFunc(owners, func(o string) bool { return strings.HasPrefix(strings.TrimLeft(f.name, "_"), o) }) {
			c.wild = true
		}
	}
}

// These call through pointers only to copy and delete what they own.
var owners = []string{"ZNSt16_Sp_counted_base", "ZNSt10_Sp_counted", "ZNKSt14default_delete", "ZNSt14_Function_base", "ZNSt8functionI",
	"ZNSt3__114__shared_count", "ZNSt3__18functionI", "ZNSt3__110__function", "ZNKSt3__114default_delete"}

func (c *code) use(r ref) {
	if r.name != "" && !harmless(r.name) && !slices.Contains(c.calls, r.name) {
		c.calls = append(c.calls, r.name)
	}
	if r.shared != "" && !harmless(r.shared) && !slices.Contains(c.shares, r.shared) {
		c.shares = append(c.shares, r.shared)
	}
}

func (c *code) function(p place) (function, bool) {
	for _, f := range c.funcs[p.section] {
		if p.at >= f.from && p.at < f.to {
			return f, true
		}
	}
	return function{}, false
}

// direct finds calls without a relocation. wild means that some may go through a pointer.
func (c *code) direct(section int, f function, placed map[uint64]bool) (out []uint64, wild bool) {
	b := c.text[section]
	add := func(to uint64) bool {
		g, ok := c.function(place{section, to})
		if ok = ok && g.from == to; ok {
			out = append(out, to)
		}
		return ok
	}
	end := min(f.to, uint64(len(b)))
	if c.arm {
		for i := f.from; i+4 <= end; i += 4 {
			op := le.Uint32(b[i:])
			if op&0x7c000000 == 0x14000000 && !placed[i] {
				add(i + uint64(int64(int32(op<<6)>>4)))
			}
			wild = wild || op&0xffdffc1f == 0xd61f0000
		}
		return out, wild
	}
	for i := f.from; i+2 <= end; i++ {
		if (b[i] == 0xe8 || b[i] == 0xe9) && i+5 <= end && !placed[i+1] && add(i+5+uint64(int64(int32(le.Uint32(b[i+1:]))))) {
			i += 4
			continue
		}
		op := b[i+1] >> 3 & 7
		// The end of a number, and then a nop or clang's "and $1, %al".
		number := b[i+1] == 0x90 && (i+6 > end || b[i+5] != 0) || b[i+1] == 0x24 && i+3 <= end && b[i+2] == 1
		wild = wild || b[i] == 0xff && (op == 2 || op == 4) && !number && !placed[i+2]
	}
	return out, wild
}

func readELF(b []byte, startup bool) (*code, error) {
	e, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	syms, err := obj.Symbols(e)
	if e.Type == elf.ET_DYN {
		syms, err = e.DynamicSymbols()
	}
	if err != nil && !errors.Is(err, elf.ErrNoSymbols) {
		return nil, err
	}
	c := &code{arm: e.Machine == elf.EM_AARCH64}
	c.defs = map[string]bool{}
	for _, s := range syms {
		bind := elf.ST_BIND(s.Info)
		switch {
		case s.Name == "__gnu_lto_slim":
			return nil, errors.New("it has no machine code (is -flto on?)")
		case bind == elf.STB_LOCAL || s.Name == "":
		case s.Section != elf.SHN_UNDEF:
			c.defs[s.Name] = bind != elf.STB_GLOBAL || s.Section == obj.Common
		case bind == elf.STB_GLOBAL:
			c.needs = append(c.needs, s.Name)
		}
	}
	if !startup {
		return c, nil
	}
	c.funcs, c.refs, c.text = map[int][]function{}, map[int][]ref{}, map[int][]byte{}
	for _, s := range syms {
		if elf.ST_TYPE(s.Info) == elf.STT_FUNC && s.Section != elf.SHN_UNDEF {
			c.funcs[int(s.Section)] = append(c.funcs[int(s.Section)], function{s.Value, s.Value + max(s.Size, 1), s.Name})
		}
	}
	for _, s := range e.Sections {
		if s.Flags&elf.SHF_ALLOC != 0 && !strings.Contains(s.Name, ".") {
			c.sets = append(c.sets, "__start_"+s.Name, "__stop_"+s.Name)
		}
		if s.Type != elf.SHT_RELA || int(s.Info) >= len(e.Sections) {
			continue
		}
		in, on := e.Sections[s.Info], int(s.Info)
		init := in.Type == elf.SHT_INIT_ARRAY || in.Type == elf.SHT_PREINIT_ARRAY || in.Type == elf.SHT_FINI_ARRAY || strings.HasPrefix(in.Name, ".ctors") || strings.HasPrefix(in.Name, ".dtors")
		if !init && in.Flags&elf.SHF_EXECINSTR == 0 {
			continue
		}
		d, err := s.Data()
		if err != nil {
			return nil, err
		}
		if !init {
			if c.text[on], err = in.Data(); err != nil {
				return nil, err
			}
		}
		for ; len(d) >= 24; d = d[24:] {
			info, add := le.Uint64(d[8:]), le.Uint64(d[16:])
			i := int(info>>32) - 1 // the table is without its first, empty symbol
			if i < 0 || i >= len(syms) {
				continue
			}
			y, r := syms[i], ref{at: le.Uint64(d)}
			if c.arm {
				t := elf.R_AARCH64(uint32(info))
				r.call = t == elf.R_AARCH64_CALL26 || t == elf.R_AARCH64_JUMP26
			} else {
				t := elf.R_X86_64(uint32(info))
				r.call = t == elf.R_X86_64_PLT32 || t == elf.R_X86_64_GOTPCRELX && r.at > 1 && c.text[on][r.at-2] == 0xff
				if !init && t != elf.R_X86_64_64 {
					add += 4
				}
			}
			switch {
			case y.Section == elf.SHN_UNDEF || y.Section == obj.Common:
				r.name = y.Name
			case int(y.Section) < len(e.Sections):
				r.target = place{int(y.Section), y.Value + add}
				to := e.Sections[y.Section]
				if elf.ST_BIND(y.Info) != elf.STB_LOCAL && to.Flags&elf.SHF_WRITE != 0 && !strings.HasPrefix(to.Name, ".data.rel.ro") {
					r.shared = y.Name
				}
			}
			if init {
				c.use(r)
				c.start = append(c.start, r.target)
			} else {
				c.refs[on] = append(c.refs[on], r)
			}
		}
	}
	return c, nil
}

func readMachO(b []byte, startup bool) (*code, error) {
	m, err := mac.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if m.Symtab == nil {
		return nil, errors.New("no symbol table")
	}
	const (
		stab, typeMask, ext = 0xe0, 0x0e, 0x01
		undefined, section  = 0x0, 0x0e
		weakDef, weakRef    = 0x80, 0x40
		modInit, modTerm    = 0x9, 0xa
		pureCode            = 0x80000000
	)
	c := &code{arm: m.Cpu == macho.CpuArm64}
	c.defs = map[string]bool{}
	for _, s := range m.Symtab.Syms {
		if s.Type&stab != 0 || s.Type&ext == 0 {
			continue
		}
		switch t := s.Type & typeMask; {
		case t == undefined && s.Value != 0: // a C tentative definition
			c.defs[s.Name] = true
		case t != undefined:
			c.defs[s.Name] = s.Desc&weakDef != 0
		case s.Desc&weakRef == 0:
			c.needs = append(c.needs, s.Name)
		}
	}
	if !startup {
		return c, nil
	}
	c.funcs, c.refs, c.text = map[int][]function{}, map[int][]ref{}, map[int][]byte{}
	for _, s := range m.Symtab.Syms {
		if s.Type&stab == 0 && s.Type&typeMask == section && s.Sect > 0 && int(s.Sect) <= len(m.Sections) {
			if in := m.Sections[s.Sect-1]; in.Flags&pureCode != 0 {
				c.funcs[int(s.Sect)] = append(c.funcs[int(s.Sect)], function{s.Value - in.Addr, in.Size, s.Name})
			}
		}
	}
	for n, f := range c.funcs {
		slices.SortStableFunc(f, func(a, b function) int { return cmp.Compare(a.from, b.from) })
		f = slices.CompactFunc(f, func(a, b function) bool { return a.from == b.from })
		for i := range f[1:] {
			f[i].to = f[i+1].from
		}
		c.funcs[n] = f
	}
	for i, s := range m.Sections {
		c.sets = append(c.sets, "section$start$"+s.Seg+"$"+s.Name, "section$end$"+s.Seg+"$"+s.Name)
		init := s.Flags&0xff == modInit || s.Flags&0xff == modTerm
		if !init && s.Flags&pureCode == 0 {
			continue
		}
		d, err := s.Data()
		if err != nil {
			return nil, err
		}
		c.text[i+1] = d
		for _, l := range s.Relocs {
			const branch, addend = 2, 10
			if l.Type == addend {
				continue
			}
			r := ref{at: uint64(l.Addr), call: l.Type == branch}
			if l.Extern {
				y := m.Symtab.Syms[l.Value]
				if y.Type&typeMask != section {
					r.name = y.Name
				} else {
					to := m.Sections[y.Sect-1]
					r.target = place{int(y.Sect), y.Value - to.Addr}
					if y.Type&ext != 0 && to.Seg == "__DATA" && to.Name != "__const" {
						r.shared = y.Name
					}
				}
			} else if init && l.Value > 0 && int(l.Value) <= len(m.Sections) {
				r.target = place{int(l.Value), le.Uint64(d[l.Addr:]) - m.Sections[l.Value-1].Addr}
			}
			if init {
				c.use(r)
				c.start = append(c.start, r.target)
			} else {
				c.refs[i+1] = append(c.refs[i+1], r)
			}
		}
		slices.SortStableFunc(c.refs[i+1], func(a, b ref) int { return cmp.Compare(a.at, b.at) })
	}
	return c, nil
}

// harmless symbols only set up memory of the file's own.
func harmless(name string) bool {
	n := name
	if strings.HasPrefix(n, "__Z") || strings.HasPrefix(n, "___") || !strings.HasPrefix(n, "_Z") && strings.HasPrefix(n, "_") {
		n = n[1:] // macOS
	}
	for _, p := range []string{
		"_Znw", "_Zna", "_Zdl", "_Zda", // new and delete
		"_ZNSa", "_ZNKSa", "_ZNSs", "_ZNKSs", // allocator, string
		"_ZNSt8ios_base4Init", "_ZNSt7__cxx1112basic_string", "_ZNKSt7__cxx1112basic_string",
		"_ZNSt3__112basic_string", "_ZNKSt3__112basic_string", "_ZNSt3__1L12basic_string",
		"_ZNSt9allocator", "_ZNSt15__new_allocator", "_ZNSt8__detail15_List_node", "_ZNSt8__detail20_Prime_rehash", "_ZNKSt8__detail20_Prime_rehash",
		"_ZSt18_Rb_tree", "_ZSt28_Rb_tree", "_ZSt29_Rb_tree", "_ZSt20__throw", "_ZSt17__throw", "_ZSt19__throw", "_ZSt16__throw", "_ZSt24__throw", "_ZSt25__throw", "_ZSt28__throw",
		"_ZNSt3__119__shared_weak_count", "_ZNKSt3__119__shared_weak_count", "_ZNSt20bad_array_new_length", "_ZNSt12length_error", "_ZNSt11logic_error", "_ZNSt9bad_alloc", "_ZNSt9exception", "_ZNKSt9exception",
		"_ZTISt", "_ZTVSt", "_ZTINSt", "_ZTVNSt", "_ZTVN10__cxxabiv1",
	} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	if strings.HasPrefix(name, "__aarch64_") { // atomic instructions, if the processor has them
		return true
	}
	switch strings.TrimLeft(name, "_") {
	case "cxa_atexit", "cxa_guard_acquire", "cxa_guard_release", "cxa_guard_abort", "cxa_throw_bad_array_new_length", "cxa_begin_catch", "cxa_end_catch", "cxa_rethrow",
		"cxa_allocate_exception", "cxa_free_exception", "cxa_throw", "cxa_pure_virtual",
		"dso_handle", "libc_single_threaded", "stack_chk_fail", "stack_chk_guard", "Unwind_Resume", "gxx_personality_v0", "GLOBAL_OFFSET_TABLE_", "clang_call_terminate", "ZSt9terminatev",
		"memcpy", "memmove", "memset", "memcmp", "bzero", "strlen", "strcmp", "malloc", "free":
		return true
	}
	return false
}
