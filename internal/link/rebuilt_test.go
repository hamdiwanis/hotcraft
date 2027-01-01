package link

import (
	"errors"
	"maps"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

const leaning = `
int usleep(unsigned);
extern int out, more;
static int level = 1, last, third = 3, fourth = 4;
__attribute__((noinline)) static int spares(int x) { return x + 2; }
__attribute__((noinline, const)) static int fixed(int x) { return x + 1; }
void calls(int x) { out = spares(x); }
void keeps(void) {
	int r = fixed(level + third * fourth);
	for (;;) {
		out = r;
		usleep(500);
	}
}
void set(int x) { last = x; third = level++, fourth++; more = last; }
`

// TestRebuilt is about files of which the program has other code than hcc's compile.
func TestRebuilt(t *testing.T) {
	if b, _ := exec.Command("gcc", "--version").Output(); runtime.GOOS != "linux" || runtime.GOARCH != "arm64" || strings.Contains(string(b), "clang") {
		t.Skip("only gcc for arm64 makes such code")
	}
	open := func(src string, more ...string) *obj.File {
		t.Helper()
		o, err := compiled("a.c", src, append([]string{"gcc", "-O2", "-g", "-ffunction-sections"}, more...)...)
		if err != nil {
			t.Fatal(err)
		}
		f, err := obj.OpenOptimised(o)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	own := []string{"-fdata-sections", "-fno-ipa-ra"}
	was, old := open(leaning), open(leaning, own...)
	if was.Defs["keeps"].Atom.Size == old.Defs["keeps"].Atom.Size {
		t.Error("the program has the same code, so this tests nothing")
	}
	for _, c := range []struct{ name, old, new, patched, avoid string }{
		{"the same registers", "x + 2", "x + 3", "spares", "calls:spares"},
		{"another register", "return x + 2", `__asm__ volatile("mov x1, 0" ::: "x1"); return x + 2`, "calls spares", "calls"},
		{"an unknown function", "return x + 2", "usleep(1); return x + 2", "calls spares", "calls"},
		{"a result that is used again", "x + 1", "x + 7", "fixed", "keeps:fixed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &Program{Globals: map[string]*Known{}, Locals: map[string]map[string]*Known{source: {}}, Objects: map[string]*obj.File{},
				Partial: map[string]bool{source: true}, Optimised: map[string]bool{source: true}, Foreign: map[string]string{},
				Lookup: func(n string) (uint64, error) { return 0, errors.New("no " + n) },
				Read:   func(at, n uint64) []byte { return was.Atoms[(at-0x400000)/0x1000].Data[:n] },
				Page:   4096, Code: 0x500000, CodeEnd: 0x510000, DataAt: 0x510000, DataEnd: 0x520000, JumpSize: 4}
			for i, a := range was.Atoms {
				if a.Name() != "" {
					p.table(source, a.Names[0].Global)[a.Name()] = &Known{Addr: 0x400000 + uint64(i)*0x1000, Size: a.Size}
				}
			}
			for i, n := range []string{"usleep", "out", "more", "level", "last"} {
				if p.Locals[source][n] == nil {
					p.Globals[n] = &Known{Addr: 0x480000 + uint64(i)*0x100, Size: 4}
				}
			}
			p.Baseline(source, old)
			p.Rebuilt = map[string]*Rebuilt{source: NewRebuilt(was, open(leaning, "-fno-ipa-ra"), nil, nil)}
			patch, err := p.Link([]Change{{Source: source, New: open(strings.Replace(leaning, c.old, c.new, 1), own...)}})
			if err != nil {
				t.Fatal(err)
			}
			var patched, avoid []string
			for _, r := range patch.Redirects {
				patched = append(patched, r.Name)
			}
			for _, s := range patch.Avoid {
				n := strings.TrimSuffix(s.Name+":"+s.Result, ":")
				avoid = append(avoid, n)
				k, last := p.Globals[s.Name], uint64(0)
				for _, r := range was.Defs[s.Name].Atom.Relocs {
					if a := r.Sym.Atom; a != nil && a.Name() == s.Result {
						last = r.Off + 4
					}
				}
				if s.From != k.Addr+max(last, 1) || s.To != k.Addr+k.Size && s.To != k.Addr+k.Size-3 {
					t.Errorf("%+v isn't what follows the last call, %#x after the start %#x", s, last, k.Addr)
				}
			}
			slices.Sort(patched)
			if got := strings.Join(patched, " "); got != c.patched {
				t.Errorf("patched %q, want %q", got, c.patched)
			}
			if got := strings.Join(slices.Compact(avoid), " "); got != c.avoid {
				t.Errorf("%q must not run, want %q", got, c.avoid)
			}
		})
	}
}

// TestRebuiltCopies is about files with code that the program doesn't have from them.
func TestRebuiltCopies(t *testing.T) {
	leaf := fn{body: "1", global: true}
	was := funcs{"f": {body: "1", calls: "leaf", global: true}, "inline": {body: "1", calls: "leaf", global: true, weak: true}, "hidden": {body: "1", calls: "leaf"}, "leaf": leaf}
	now := maps.Clone(was)
	now["leaf"] = fn{body: "2", global: true}
	for _, c := range []struct {
		name         string
		others, lost map[string]bool
		careful      bool
		patched, err string
	}{
		{"nothing expected", nil, nil, true, "leaf", ""},
		{"another file's copy", map[string]bool{"inline": true}, nil, true, "inline leaf", ""},
		{"nothing known", nil, nil, false, "f hidden inline leaf", ""},
		{"no symbol", nil, map[string]bool{"hidden": true}, false, "", "the program has no copy of hidden that can be replaced"},
	} {
		f := file(nil, was)
		p := built(f, was)
		for n := range c.lost {
			delete(p.Locals[source], n)
		}
		careful := f
		if !c.careful {
			careful = nil
		}
		p.Rebuilt = map[string]*Rebuilt{source: NewRebuilt(f, careful, c.others, c.lost)}
		patch, err := p.Link([]Change{{Source: source, New: file(nil, now)}})
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: %v", c.name, err)
			}
		} else if err != nil || redirected(patch) != c.patched {
			t.Errorf("%s: %v, replaced %q", c.name, err, redirected(patch))
		}

		if c.err == "" {
			p = built(f, was)
			p.Rebuilt = map[string]*Rebuilt{source: NewRebuilt(f, careful, c.others, c.lost)}
			patch, err = deoptimize(p, file(nil, now), never)
			if want := strings.TrimSpace(strings.TrimSuffix(c.patched, "leaf")); err != nil || names(patch.Avoid) != want {
				t.Errorf("%s: %v, without optimisation not while in %q, want %q", c.name, err, names(patch.Avoid), want)
			}
		}
	}
}
