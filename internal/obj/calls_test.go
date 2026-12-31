package obj

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The address of a function is its start, however an instruction gets it: the
// addends on x86 differ by what follows the place in the instruction.
func TestAt(t *testing.T) {
	const source = `typedef int (*fn)(int);
int global(int n) { return n + 1; }
static int local(int n) { return n + 2; }
__attribute__((weak)) int weak(int n) { return n + 3; }
int numbers[4];
fn kept;
fn table[] = {global, local, weak};
fn get(int n) { return n ? global : n > 3 ? local : weak; }
void set(void) { kept = local; numbers[2] = 0x1234567; }
void both(void) { kept = global; }
int is(fn f) { return (f == global) + (f == local) * 2 + (weak != 0) * 4; }
int call(int n) { return global(n) + local(n) + weak(n) + kept(n); }
int tail(int n) { return global(n); }
int jump(int n) {
	void *volatile to = n ? &&one : &&two;
	goto *to;
one:
	return call(1);
two:
	return call(2);
}
`
	for _, options := range []string{"-O0", "-O0 -fPIC", "-O0 -fPIE", "-O0 -fno-pie", "-O0 -fPIC -fno-plt", "-O2", "-O2 -fPIC", "-O2 -fPIE", "-O2 -fno-pie", "-O2 -fPIC -fno-plt"} {
		if runtime.GOOS == "darwin" && strings.Contains(options, "-fno-") {
			continue
		}
		f := compile(t, ".c", source, append(strings.Fields(options), "-fno-inline")...)
		functions := 0
		for _, a := range f.Atoms {
			for _, r := range a.Relocs {
				to := r.Sym.Atom
				if to == nil {
					continue
				}
				at := f.At(a, r, r.Sym)
				switch {
				case to.Kind == Text && to != a:
					if functions++; at != 0 && !(a.Kind != Text && strings.HasSuffix(to.Name(), "jump")) { // clang may have a table of labels
						t.Errorf("%s: %s refers to %s+%d with relocation %d, addend %d", options, a.Name(), to.Name(), at, r.Kind, r.Add)
					}
				case to.Name() == "numbers" && r.Kind != GOTPCRel32 && a.Kind == Text:
					if at != 0 && at != 8 {
						t.Errorf("%s: %s refers to numbers+%d", options, a.Name(), at)
					}
				}
			}
		}
		if functions < 10 {
			t.Errorf("%s: only %d references to functions", options, functions)
		}
	}
}

// In data, an offset counts from the start of the table or from the entry.
func TestAtInTables(t *testing.T) {
	fn := &Atom{Kind: Text, Size: 64}
	table := &Atom{Kind: ROData, Size: 64}
	user := &Atom{Kind: Text, Relocs: []Reloc{{Off: 3, Kind: PCRel32, Sym: &Sym{Atom: table, Off: 16}, Add: -4}}}
	f := &File{Atoms: []*Atom{fn, table, user}}
	start := func(off uint64) *Sym { return &Sym{Atom: table, Off: off} }
	for _, c := range []struct {
		r    Reloc
		want int64
	}{
		{Reloc{Off: 8, Kind: PCRel32, Add: 8}, 0},   // .long fn - table
		{Reloc{Off: 8, Kind: PCRel32}, 0},           // .long fn - .
		{Reloc{Off: 8, Kind: PCRel32, Add: 28}, 20}, // .long label - table
		{Reloc{Off: 24, Kind: Offset32, Add: 8}, 0}, // the table at 16
		{Reloc{Off: 24, Kind: Offset32, Add: 28}, 20},
		{Reloc{Off: 24, Kind: Call32, Add: 8}, 0},
		{Reloc{Off: 24, Kind: Diff32, Sub: start(16)}, 0},
		{Reloc{Off: 24, Kind: Diff32, Sub: start(0), Add: -16}, 0},
		{Reloc{Off: 24, Kind: Diff32, Sub: start(24)}, 0},
		{Reloc{Off: 24, Kind: Diff64, Sub: start(16), Add: 20}, 20},
		{Reloc{Off: 24, Kind: Diff32, Sub: &Sym{Atom: fn, Off: 4}, Add: 20}, 20}, // of two labels
		{Reloc{Off: 24, Kind: Abs64}, 0},
		{Reloc{Off: 24, Kind: Abs64, Add: 20}, 20},
		{Reloc{Off: 24, Kind: GOTPCRel32, Add: 8}, 0},
	} {
		if at := f.At(table, c.r, &Sym{Atom: fn}); at != c.want {
			t.Errorf("%+v leads to %d, want %d", c.r, at, c.want)
		}
	}

	source := "int a(int), b(void);\n"
	for _, fn := range []string{"one", "two"} {
		source += "int " + fn + "(int n) { switch (n) {"
		for i := range 20 {
			source += fmt.Sprintf(" case %d: return a(%d) %s;", i, i*i%7, []string{"+ 7", "* 3", "- n", "^ b()"}[i%4])
		}
		source += " } return 0; }\n"
	}
	for _, options := range []string{"-O2 -fPIC", "-O2 -fno-data-sections -fPIC"} {
		f, n := compile(t, ".c", source, strings.Fields(options)...), 0
		for _, a := range f.Atoms {
			if a.Kind == Text || a.Kind == Init {
				continue
			}
			for _, r := range a.Relocs {
				if to := r.Sym.Atom; to != nil && to.Kind == Text {
					if n++; !slices.Contains(f.Cases(to), f.At(a, r, r.Sym)) {
						t.Errorf("%s: a case of %s at %d, want one of %v", options, to.Name(), f.At(a, r, r.Sym), f.Cases(to))
					}
				}
			}
		}
		if n < 12 && runtime.GOARCH == "amd64" && runtime.GOOS == "linux" {
			t.Errorf("%s: only %d cases", options, n)
		}
	}
}
