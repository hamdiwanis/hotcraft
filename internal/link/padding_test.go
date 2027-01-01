package link

import (
	"debug/elf"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

const padded = `
int usleep(unsigned);
int out;
static int level = 1, third = 3;
__attribute__((noinline, const)) static int fixed(int x) { return (x + 1) * 12345 ^ 0x5555; }
__attribute__((used)) static void before(void) { __asm__(".rept NOPS\n nop\n .endr"); }
__attribute__((noinline)) static void leaves(int a) { out = a; }
void keeps(int a) {
	if (__builtin_expect(a < 5, 1)) return leaves(a);
	int r = fixed(level + third);
	for (;;) {
		out = r;
		usleep(500);
	}
}
int main(int argc, char **argv) {
	(void)argv;
	level = third = argc;
	if (argc > 9) keeps(1);
	return 0;
}
`

// TestPadding is about programs whose object file has all functions in one section: their
// jumps to other functions may be shorter than in hcc's compile, and the padding in front of
// a loop different.
func TestPadding(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the compiler on macOS doesn't align loops")
	}
	arm64 := runtime.GOARCH == "arm64"
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	version, err := exec.Command(cc, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	clang := strings.Contains(string(version), "clang")
	own := []string{cc, "-O2", "-g", "-ffunction-sections", "-fdata-sections"}
	if arm64 && !clang {
		own = append(own, "-fno-ipa-ra")
	}
	other := 0
	for nops := range 8 {
		src := strings.Replace(padded, "NOPS", strconv.Itoa(nops), 1)
		open := func(src string, command ...string) *obj.File {
			t.Helper()
			o, err := compiled("a.c", src, command...)
			if err != nil {
				t.Fatal(err)
			}
			f, err := obj.OpenOptimised(o)
			if err != nil {
				t.Fatal(err)
			}
			return f
		}
		in := filepath.Join(t.TempDir(), "a.c")
		exe := strings.TrimSuffix(in, ".c")
		if err := os.WriteFile(in, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command(cc, "-O2", "-g", "-o", exe, in).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, b)
		}
		f, err := elf.Open(exe)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		p := &Program{Globals: map[string]*Known{}, Locals: map[string]map[string]*Known{source: {}}, Objects: map[string]*obj.File{},
			Partial: map[string]bool{source: true}, Optimised: map[string]bool{source: true}, Foreign: map[string]string{},
			Lookup: func(string) (uint64, error) { return 0x400000, nil },
			Page:   4096, Code: 0x500000, CodeEnd: 0x510000, DataAt: 0x510000, DataEnd: 0x520000, JumpSize: hostJump()}
		symbols, err := f.Symbols()
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range symbols {
			if kind := elf.ST_TYPE(s.Info); kind == elf.STT_FUNC || kind == elf.STT_OBJECT {
				p.table(source, elf.ST_BIND(s.Info) != elf.STB_LOCAL)[s.Name] = &Known{Addr: s.Value, Size: s.Size}
			}
		}
		code := func(k *Known) []byte {
			text := f.Section(".text")
			if k == nil || k.Size == 0 || k.Addr < text.Addr || k.Addr+k.Size > text.Addr+text.Size {
				return nil
			}
			b := make([]byte, k.Size)
			if _, err := text.ReadAt(b, int64(k.Addr-text.Addr)); err != nil {
				t.Fatal(err)
			}
			return b
		}
		p.Read = func(at, n uint64) []byte { return code(&Known{Addr: at, Size: n}) }
		p.Baseline(source, open(src, own...))
		k := p.Globals["keeps"]
		is := func(f *obj.File) bool {
			shifts, is := f.Shifts(f.Defs["keeps"].Atom, code(k))
			if len(shifts) > 0 {
				other++
			}
			return is
		}
		if !is(p.Objects[source]) {
			f := open(src, cc, "-O2", "-g", "-ffunction-sections")
			if p.Rebuilt = map[string]*Rebuilt{source: NewRebuilt(f, f, nil, nil)}; !is(f) {
				t.Fatalf("%d nops: the program has other code", nops)
			}
		}
		patch, err := p.Link([]Change{{Source: source, New: open(strings.Replace(src, "x + 1", "x + 7", 1), own...)}})
		if err != nil {
			t.Fatal(err)
		}
		sites := map[bool]uint64{} // behind the last call of fixed, and of something else
		for i, b := 0, code(k); i+4 < len(b); i++ {
			var to, next uint64
			switch word := binary.LittleEndian.Uint32(b[i:]); {
			case arm64 && i%4 == 0 && word>>26 == 0x25:
				next = k.Addr + uint64(i) + 4
				to = next - 4 + uint64(int64(int32(word<<6)>>6)*4)
			case !arm64 && b[i] == 0xe8:
				next = k.Addr + uint64(i) + 5
				to = next + uint64(int64(int32(binary.LittleEndian.Uint32(b[i+1:]))))
			default:
				continue
			}
			sites[to == p.Locals[source]["fixed"].Addr] = next
		}
		var last Span
		for _, s := range patch.Avoid {
			if s.Name == "keeps" && s.From > last.From {
				last = s
			}
		}
		if sites[true] == 0 || sites[false] == 0 {
			t.Fatalf("no calls in %x", code(k))
		}
		if last.From != sites[true] || last.To <= sites[false] || last.To > k.Addr+k.Size {
			t.Errorf("%d nops: a thread must not be in %#x to %#x, but it would return from the calls to %#x and %#x", nops, last.From, last.To, sites[true], sites[false])
		}
	}
	if other == 0 && !clang {
		t.Error("the program has every instruction at the same place, so this tests nothing")
	}
}
