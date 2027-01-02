package link

import (
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/wincc"
)

const windowsProgram = `
struct Hero { int x; int twice() const; };
Hero hero;
int points = 3;
static int hidden = 4;
extern "C" const int levels[3] = {1, 2, 3};
static int add(int n) { static int calls; calls++; return n + hidden + calls; }
__declspec(noinline) inline int shared(int n) { static int seen; return seen += n; }
int Hero::twice() const { return 2 * x; }
int step(int n) { return add(n) + shared(n) + levels[n % 3]; }
extern "C" int main() { return step(points) + hero.twice(); }
`

// windowsImage returns what hcc knows about a linked program that was built from a file.
func windowsImage(t *testing.T, object string) (*image.Image, *Program) {
	t.Helper()
	im, err := image.Open(wincc.Link(t, object))
	if err != nil {
		t.Fatal(err)
	}
	p := &Program{Globals: map[string]*Known{}, Locals: map[string]map[string]*Known{}, Objects: map[string]*obj.File{}, Partial: map[string]bool{}, Fresh: map[string]bool{},
		Unsure: map[string]*Unsure{}, Optimised: map[string]bool{}, Blocks: new(uint64), JumpSize: 5, Page: 4096, Windows: true}
	p.Header = im.Base()
	p.Code = p.Header + 16<<20
	p.CodeEnd, p.DataAt = p.Code+1<<20, p.Code+1<<20
	p.DataEnd = p.DataAt + 1<<20
	p.Lookup = func(name string) (uint64, error) {
		if name == "far" {
			return 0x7ffe12345670, nil
		}
		return 0, nil
	}
	known := func(syms map[string]image.Sym) map[string]*Known {
		out := map[string]*Known{}
		for n, y := range syms {
			out[n] = &Known{Addr: y.Addr, Size: y.Size, TLS: y.TLS}
		}
		return out
	}
	p.Globals = known(im.Globals)
	p.Locals["a.cpp"] = known(im.Locals(0))
	f, err := obj.Open(object)
	if err != nil {
		t.Fatal(err)
	}
	p.Baseline("a.cpp", f)
	return im, p
}

func TestWindows(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile wincc.Compile) {
		im, p := windowsImage(t, compile("a.cpp", windowsProgram))
		edit := func(pairs ...string) (*Patch, error) {
			t.Helper()
			f, err := obj.Open(compile("a.cpp", strings.NewReplacer(pairs...).Replace(windowsProgram)))
			if err != nil {
				t.Fatal(err)
			}
			return p.Link([]Change{{Source: "a.cpp", New: f}})
		}
		if patch, err := edit(); err != nil || len(patch.Redirects) > 0 || len(patch.Code) > 0 {
			t.Fatalf("without a change: %+v, %v", patch, err)
		}
		patch, err := edit("return n + hidden", "if (n > 100) { n++; } return n - hidden", "struct Hero {", "\n\nstruct Hero {")
		if err != nil {
			t.Fatal(err)
		}
		if names := patch.Names(); !slices.Equal(names, []string{"?add@@YAHH@Z"}) {
			t.Errorf("changed: %q", names)
		}
		locals := im.Locals(0)
		if at := patch.Redirects[0].At; at != locals["add"].Addr {
			t.Errorf("it replaces what is at %#x, not %+v", at, locals["add"])
		}
		targets := map[uint64]bool{}
		for i := 0; i+4 <= len(patch.Code); i++ {
			targets[patch.CodeAddr+uint64(i)+4+uint64(int64(int32(binary.LittleEndian.Uint32(patch.Code[i:]))))] = true
		}
		for _, n := range []string{"hidden", "add::calls"} {
			if !targets[locals[n].Addr] {
				t.Errorf("the new code doesn't use %s of the program, at %#x", n, locals[n].Addr)
			}
		}
		if patch.UnwindLen != 12 {
			t.Fatalf("the unwind table has %d bytes", patch.UnwindLen)
		}
		table := patch.Data[patch.Unwind-patch.DataAddr:]
		if from, to := binary.LittleEndian.Uint32(table), binary.LittleEndian.Uint32(table[4:]); p.Header+uint64(from) != patch.CodeAddr || to <= from || uint64(to-from) > patch.Redirects[0].ToSize {
			t.Errorf("the unwind table is about %#x to %#x, and the function is at %#x", from, to, patch.CodeAddr)
		}
		if info := p.Header + uint64(binary.LittleEndian.Uint32(table[8:])) - patch.DataAddr; info >= uint64(len(patch.Data)) || patch.Data[info]&7 != 1 {
			t.Errorf("no unwind information at %#x", info)
		}

		patch, err = edit("int step(int n) { return", "extern \"C\" __declspec(dllimport) int far(int);\nint step(int n) { return far(n) +")
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.Index(patch.Data, 0x70); i < 0 || !strings.Contains(string(patch.Data), "\x70\x56\x34\x12\xfe\x7f\x00\x00") {
			t.Errorf("no place has the address of the library's function: %x", patch.Data)
		}

		var re *Restart
		if _, err := edit("int step(int n) { return", "int gone(int);\nint step(int n) { return gone(n) +"); !errors.As(err, &re) || len(re.Missing) != 1 {
			t.Errorf("a function that nothing has: %v", err)
		}
		if _, err := edit("int step(int n) { return", "static __declspec(thread) int mine;\nint step(int n) { return mine +"); !errors.As(err, &re) || !strings.Contains(err.Error(), "thread-local") {
			t.Errorf("a new thread-local: %v", err)
		}
	})
}
