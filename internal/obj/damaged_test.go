package obj

import (
	"bytes"
	"cmp"
	"debug/elf"
	"debug/macho"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const damagedSource = `int seen; const char *text = "text";
int g(int n) { if (n > 9) throw n; return n; }
int f(int n) { try { return g(n) + seen; } catch (int e) { return e + text[0]; } }
`

// whole returns an object file for each system that a compiler here can make.
func whole(t *testing.T) map[string][]byte {
	out, compilers := map[string][]byte{}, map[string][]string{"darwin": {"clang", "-target", "arm64-apple-macos13"}}
	compilers[runtime.GOOS] = []string{cmp.Or(os.Getenv("CXX"), "c++")}
	for goos, cc := range compilers {
		if _, err := exec.LookPath(cc[0]); err != nil {
			continue
		}
		path := filepath.Join(t.TempDir(), "a.o")
		cmd := exec.Command(cc[0], append(cc[1:], "-x", "c++", "-g", "-fexceptions", "-ffunction-sections", "-c", "-", "-o", path)...)
		cmd.Stdin = strings.NewReader(damagedSource)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", cc, err, b)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		out[goos] = b
	}
	return out
}

func TestDamaged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.o")
	bad := func(name string, b []byte, change func([]byte)) {
		b = slices.Clone(b)
		change(b)
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Open(path)
		if _, err2 := OpenOptimised(path); err == nil || err2 == nil || !strings.HasPrefix(err.Error(), path+": ") {
			t.Errorf("%s: %v, and with optimisation %v", name, err, err2)
		}
	}
	files := whole(t)
	if b := files["linux"]; b != nil {
		e, err := elf.NewFile(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		syms, err := e.Symbols()
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(syms, func(s elf.Symbol) bool { return s.Name == "_Z1fi" })
		symbol := e.SectionByType(elf.SHT_SYMTAB).Offset + uint64(i+1)*elf.Sym64Size
		rela := e.Section(".rela.text._Z1fi").Offset
		bad("a short record of a function", b, func(b []byte) {
			frames := b[e.Section(".eh_frame").Offset:]
			function := frames[4+le.Uint32(frames):]
			le.PutUint32(function, 4)
			le.PutUint32(function[8:], 0) // no more records
		})
		bad("a function behind its section", b, func(b []byte) { le.PutUint64(b[symbol+8:], 1<<40) })
		bad("a reference to no symbol", b, func(b []byte) { le.PutUint32(b[rela+12:], 1<<30) })
		bad("a reference from behind the section", b, func(b []byte) { le.PutUint64(b[rela:], 1<<40) })
	}
	if b := files["darwin"]; b != nil {
		m, err := macho.NewFile(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		at := func(name string) uint32 {
			i := slices.IndexFunc(m.Symtab.Syms, func(s macho.Symbol) bool { return s.Name == name })
			return le.Uint32(m.Symtab.LoadBytes[8:]) + 16*uint32(i)
		}
		symbol, data := at("__Z1fi"), at("_text")
		text, unwind := m.Section("__text").Reloff, m.Section("__compact_unwind").Reloff
		bad("a symbol in no section", b, func(b []byte) { b[symbol+5] = 0 })
		bad("a symbol in front of its section", b, func(b []byte) { le.PutUint64(b[data+8:], 0) })
		bad("a symbol in a section that isn't there", b, func(b []byte) { b[symbol+5] = 200 })
		bad("a reference to no symbol", b, func(b []byte) { b[text+6] = 0x7f })
		bad("a reference from behind the section", b, func(b []byte) { le.PutUint32(b[text:], 1<<24) })
		bad("unwind information for no section", b, func(b []byte) { b[unwind+4] = 200 })
	}
}

func TestDamagedAnywhere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.o")
	r := rand.New(rand.NewSource(1))
	values := []uint32{0, 1, 2, 0xff, 1 << 24, 0x7fffffff, 0xffffffff}
	for _, b := range whole(t) {
		for range 300 {
			b := slices.Clone(b)
			for range 1 + r.Intn(4) {
				le.PutUint32(b[r.Intn(len(b)/4)*4:], values[r.Intn(len(values))])
			}
			if err := os.WriteFile(path, b, 0o600); err != nil {
				t.Fatal(err)
			}
			if f, err := OpenDebug(path); err == nil {
				f.Debug()
			}
			OpenOptimised(path)
		}
	}
}

func TestDamagedNet(t *testing.T) {
	read := func() (err error) {
		defer Damaged("a.o", &err)
		return []error{}[len(os.Args)]
	}
	if err := read(); err == nil || !strings.HasPrefix(err.Error(), "a.o is damaged") {
		t.Error(err)
	}
}
