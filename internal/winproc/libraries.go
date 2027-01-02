package winproc

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
)

// Module is a file that a process has loaded: the program, or a library.
type Module struct {
	Base, Size uint64
	Path       string
}

func (m *Module) name() string {
	return strings.ToLower(path.Base(strings.ReplaceAll(m.Path, `\`, "/")))
}

// loaded is a module with what its file says, read from memory.
type loaded struct {
	Module
	head      []byte
	exports   map[string]export
	byNumber  map[uint32]string
	libraries []string // that it asks for
}

type export struct {
	at    uint64
	other string // the library and the name, if that one has it
}

const (
	dirExports = 0
	dirImports = 1
	dirUnwind  = 3
)

func readModule(mem Memory, m Module) (*loaded, error) {
	l := &loaded{Module: m}
	bad := fmt.Errorf("%s isn't readable in memory", m.name())
	head, err := mem.Read(m.Base, 4096)
	if err != nil {
		return nil, err
	}
	const optional, directories = 24, 112
	if string(head[:2]) != "MZ" || le.Uint32(head[0x3c:]) > 3000 {
		return nil, bad
	}
	if l.head = head[le.Uint32(head[0x3c:]):]; string(l.head[:4]) != "PE\x00\x00" || le.Uint16(l.head[optional:]) != 0x20b {
		return nil, bad
	}
	l.head = l.head[optional+directories:]
	return l, errors.Join(l.readExports(mem), l.readImports(mem))
}

// part returns one of the tables that the file begins with.
func (l *loaded) part(mem Memory, n int) (at uint64, b []byte, err error) {
	off, size := le.Uint32(l.head[8*n:]), le.Uint32(l.head[8*n+4:])
	if size == 0 || uint64(off)+uint64(size) > l.Size {
		return 0, nil, nil
	}
	b, err = mem.Read(l.Base+uint64(off), int(size))
	return l.Base + uint64(off), b, err
}

func (l *loaded) readExports(mem Memory) (err error) {
	l.exports, l.byNumber = map[string]export{}, map[uint32]string{}
	start, b, err := l.part(mem, dirExports)
	if err != nil || len(b) < 40 {
		return err
	}
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("what %s offers can't be read", l.name())
		}
	}()
	text := func(at uint32) string {
		s, _, _ := strings.Cut(string(b[at:min(int(at)+4096, len(b))]), "\x00")
		return s
	}
	first := uint32(start - l.Base)
	number, functions, names, numbers := le.Uint32(b[16:]), le.Uint32(b[28:])-first, le.Uint32(b[32:])-first, le.Uint32(b[36:])-first
	for i := range le.Uint32(b[24:]) {
		n := uint32(le.Uint16(b[numbers+2*i:]))
		name, to := text(le.Uint32(b[names+4*i:])-first), le.Uint32(b[functions+4*n:])
		e := export{at: l.Base + uint64(to)}
		if to-first < uint32(len(b)) {
			e = export{other: text(to - first)}
		}
		l.exports[name], l.byNumber[number+n] = e, name
	}
	return nil
}

func (l *loaded) readImports(mem Memory) error {
	_, b, err := l.part(mem, dirImports)
	if err != nil {
		return err
	}
	for ; len(b) >= 20 && le.Uint32(b[12:]) != 0; b = b[20:] {
		name, err := mem.Read(l.Base+uint64(le.Uint32(b[12:])), 64)
		if err != nil {
			return err
		}
		s, _, _ := strings.Cut(string(name), "\x00")
		l.libraries = append(l.libraries, strings.ToLower(s))
	}
	return nil
}

// Libraries finds functions in what a program has loaded.
type Libraries []*loaded // the program is the first

// real returns the library that stands behind a name of a contract, such as
// api-ms-win-crt-heap-l1-1-0.dll.
func real(name string) string {
	switch {
	case strings.HasPrefix(name, "api-ms-win-crt-"):
		return "ucrtbase.dll"
	case strings.HasPrefix(name, "api-ms-"), strings.HasPrefix(name, "ext-ms-"):
		return "kernelbase.dll"
	}
	return name
}

// ofLanguage reports whether a library has the functions of C or C++. A program may have
// several, each with a heap and files of its own.
func ofLanguage(name string) bool {
	return slices.ContainsFunc([]string{"ucrtbase", "msvcr", "vcruntime", "msvcp", "concrt"}, func(s string) bool { return strings.HasPrefix(name, s) })
}

// Find returns the address of a function or a variable that a library has, or 0. What the program was
// linked with comes first, as a new build would take that.
func (ls Libraries) Find(name string) (uint64, error) {
	direct := map[string]bool{}
	for _, n := range ls[0].libraries {
		direct[real(n)] = true
	}
	for _, linked := range []bool{true, false} {
		var at uint64
		var in string
		for _, l := range ls[1:] {
			if direct[l.name()] != linked || !linked && ofLanguage(l.name()) {
				continue
			}
			to := ls.follow(l, name, 0)
			newer := strings.HasPrefix(l.name(), "ucrtbase")
			if to == 0 || to == at || newer && strings.HasPrefix(in, "vcruntime") {
				continue
			} else if at != 0 && !(strings.HasPrefix(in, "ucrtbase") && strings.HasPrefix(l.name(), "vcruntime")) {
				return 0, fmt.Errorf("both %s and %s have %s, and hcc can't tell which one the program would use", in, l.name(), name)
			}
			at, in = to, l.name()
		}
		if at != 0 {
			return at, nil
		}
	}
	return 0, nil
}

// follow finds what a library offers, which may be in another one.
func (ls Libraries) follow(l *loaded, name string, deep int) uint64 {
	e, ok := l.exports[name]
	if !ok || e.other == "" {
		return e.at
	}
	i := strings.LastIndexByte(e.other, '.')
	if i < 0 || deep > 8 {
		return 0
	}
	to, name := real(strings.ToLower(e.other[:i])+".dll"), e.other[i+1:]
	for _, next := range ls {
		if next.name() != to {
			continue
		}
		if s, numbered := strings.CutPrefix(name, "#"); numbered {
			n, _ := strconv.ParseUint(s, 10, 32)
			name = next.byNumber[uint32(n)]
		}
		if at := ls.follow(next, name, deep+1); at != 0 {
			return at
		}
	}
	return 0
}
