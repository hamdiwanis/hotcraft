package link

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// What a save adds to several modules is there once if a new build has it
// once, and otherwise in each.
func TestShared(t *testing.T) {
	t.Parallel()
	texts := map[string]string{
		"variable": "__attribute__((weak)) int n = 5; void *f(void) { return &n; }",
		"function": "__attribute__((weak)) int n(void) { return 5; } void *f(void) { return n; }",
		"class":    "int g(void) { return 1; } __attribute__((weak)) int (*const n)(void) __asm__(UNDER \"_ZTVN\") = g; void *f(void) { return (void *)&n; }",
	}
	for _, e := range []struct {
		name          string
		in            []Scope
		saves         [][]int // the modules that each save changes
		exports       bool
		unique        bool
		near          Bond
		under         [2]int // the first stays as long as the second
		odd           int
		want, unusual string // where each module's pointer goes; unusual is for functions, or for macOS
	}{
		{name: "program and library", in: []Scope{Main, Linked}, saves: [][]int{{0, 1}}, want: "aa"},
		{name: "library first", in: []Scope{Main, Linked}, saves: [][]int{{1}, {0}}, want: "aa"},
		{name: "program first", in: []Scope{Main, Linked}, saves: [][]int{{0}, {1}}, want: "aa"},
		{name: "libraries", in: []Scope{Main, Linked, Needed}, saves: [][]int{{2}, {1}}, want: "-aa"},
		{name: "plug-in of a library", in: []Scope{Main, Linked, Opened}, saves: [][]int{{1}, {2}}, want: "-aa"},
		{name: "all", in: []Scope{Main, Linked, Opened}, saves: [][]int{{1}, {2}, {0}}, want: "aaa"},
		{name: "program and plug-in", in: []Scope{Main, Opened}, saves: [][]int{{0}, {1}}, want: "ab"},
		{name: "at once", in: []Scope{Main, Opened}, saves: [][]int{{0, 1}}, want: "ab"},
		{name: "program that exports", in: []Scope{Main, Opened}, exports: true, saves: [][]int{{0}, {1}}, want: "aa"},
		{name: "program that exports, last", in: []Scope{Main, Opened}, exports: true, saves: [][]int{{1}, {0}}, want: "which the program can close"},
		{name: "plug-ins", in: []Scope{Main, Opened, Opened}, saves: [][]int{{1}, {2}}, want: "-ab", unusual: "can't tell"},
		{name: "unique", in: []Scope{Main, Opened, Opened}, unique: true, saves: [][]int{{1}, {2}}, want: "-aa", unusual: "can't tell"},
		{name: "unique, the second first", in: []Scope{Main, Opened, Opened}, unique: true, saves: [][]int{{2}, {1}}, want: "-aa", unusual: "can't tell"},
		{name: "unique, at once", in: []Scope{Main, Opened, Opened}, unique: true, saves: [][]int{{1, 2}}, want: "-aa", unusual: "can't tell"},
		{name: "unique, not in the program", in: []Scope{Main, Opened, Opened}, unique: true, saves: [][]int{{0, 1}, {2}}, want: "abb", unusual: "can't tell"},
		{name: "for all", in: []Scope{Main, Global, Opened}, saves: [][]int{{1}, {2}}, want: "which the program can close", unusual: "can't tell"},
		{name: "of a plug-in", in: []Scope{Main, Opened, Opened}, near: One, under: [2]int{2, 1}, saves: [][]int{{1, 2}}, want: "-aa", unusual: "can't tell"},
		{name: "perhaps of a plug-in", in: []Scope{Main, Opened, Opened}, near: Doubtful, saves: [][]int{{1, 2}}, want: "can't tell"},
		{name: "perhaps exported", in: []Scope{Main, Needed}, saves: [][]int{{0, 1}}, want: "can't tell"},
		{name: "-Bsymbolic", in: []Scope{Main, Linked}, odd: 1, saves: [][]int{{0}, {1}}, want: "can't tell"},
		{name: "two already", in: []Scope{Main, Linked, Opened}, saves: [][]int{{0}, {2}, {1}}, want: "of their own"},
	} {
		for goos, cc := range compilers() {
			for _, cc := range cc {
				for kind, text := range texts {
					want := e.want
					if e.unusual != "" && goos == "darwin" {
						want = e.unusual
					} else if kind == "function" && e.unique {
						want = strings.NewReplacer("-aa", "-ab", "abb", "abc").Replace(want)
					}
					t.Run(fmt.Sprint(e.name, "/", kind, "/", cc[0], " ", goos), func(t *testing.T) {
						t.Parallel()
						under := map[string]string{"linux": "", "darwin": "_"}[goos]
						cc := append(slices.Clone(cc), `-DUNDER="`+under+`"`)
						old, new := object(t, cc, "void *f(void) { return 0; }"), object(t, cc, text)
						for _, d := range new.Defs {
							d.Unique = e.unique && d.Weak && d.Atom != nil && d.Atom.Kind != obj.Text
						}
						var mods []*Program
						for i, in := range e.in {
							p := apart(goos, "a.c", old, uint64(i)<<24)
							p.First, p.Scope, p.Loaded, p.Exports, p.Odd = goos == "linux", in, uint64(i), i == 0 && e.exports, i > 0 && i == e.odd
							p.Near = func(*Program) Bond { return e.near }
							p.Under = func(o *Program) bool { return e.under == [2]int{i, int(o.Loaded)} }
							p.Bound = func(_ string, own uint64) (uint64, error) { return own, nil }
							mods = append(mods, p)
						}
						to := map[int]uint64{}
						for _, save := range e.saves {
							var parts []Part
							for i, p := range mods {
								parts = append(parts, Part{Program: p})
								if slices.Contains(save, i) {
									parts[i].Changes = []Change{{Source: "a.c", New: new}}
								}
							}
							ps, err := Link(parts)
							if err != nil {
								if !strings.Contains(err.Error(), want) {
									t.Errorf("%v, want %s", err, want)
								}
								return
							}
							for i, p := range ps {
								if slices.Contains(save, i) {
									to[i] = returned(t, p)
								}
								p.Spend()
								p.Commit()
							}
						}
						got, seen := "", []uint64{}
						for i := range mods {
							if to[i] == 0 {
								got += "-"
								continue
							}
							if !slices.Contains(seen, to[i]) {
								seen = append(seen, to[i])
							}
							got += string(rune('a' + slices.Index(seen, to[i])))
						}
						if got != want {
							t.Errorf("got %s, want %s", got, want)
						}
					})
				}
			}
		}
	}
}

// returned is what the new f returns. That comes from a slot, as the
// other module may be far away.
func returned(t *testing.T, p *Patch) uint64 {
	t.Helper()
	for _, l := range p.Loaded {
		for _, c := range l.Pieces {
			if strings.TrimLeft(c.Name(), "_") != "f" {
				continue
			}
			slot := uint64(0)
			for _, r := range c.Relocs {
				at, in := c.Addr+r.Off, le.Uint32(c.Data[r.Off:])
				switch r.Kind {
				case obj.GOTPCRel32:
					slot = at + 4 + uint64(int64(int32(in)))
				case obj.GOTPage21:
					slot += at&^0xfff + uint64(in>>5&0x7ffff<<2|in>>29&3)<<12
				case obj.GOTPageOff12:
					slot += uint64(in >> 10 & 0xfff << 3)
				}
			}
			if slot >= p.DataAddr && slot+8 <= p.DataAddr+uint64(len(p.Data)) {
				return le.Uint64(p.Data[slot-p.DataAddr:])
			}
		}
	}
	t.Fatal("f has no new code")
	return 0
}

// oneAndTwo returns the program and a library that it's linked with, each made from its own a.c.
func oneAndTwo(t *testing.T, goos string, cc []string, main, library string) (*Program, *Program) {
	t.Helper()
	a, b := apart(goos, "a.c", object(t, cc, main), 0), apart(goos, "a.c", object(t, cc, library), 1<<24)
	b.Scope, b.Library, b.Name, b.Loaded = Linked, true, "libplug.so", 1
	for _, p := range []*Program{a, b} {
		p.First = goos == "linux"
		p.Bound = func(_ string, own uint64) (uint64, error) { return own, nil }
	}
	return a, b
}

func refusal(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%v, want %q", err, want)
	}
}

func each(t *testing.T, f func(t *testing.T, goos string, cc []string)) {
	for goos, cc := range compilers() {
		for _, cc := range cc {
			t.Run(cc[0]+" "+goos, func(t *testing.T) { f(t, goos, cc) })
		}
	}
}

// The code of a function that pointers lead to is in another module, which can
// lose it.
func TestSharedFunctionGone(t *testing.T) {
	const old, one, two = "void *f(void) { return 0; }", "__attribute__((weak)) int n(void) { return 1; } void *f(void) { return n; }", "__attribute__((weak)) int n(void) { return 2; } void *f(void) { return n; }"
	each(t, func(t *testing.T, goos string, cc []string) {
		a, b := oneAndTwo(t, goos, cc, old, old)
		save := func(main, library string) error {
			ps, err := Link([]Part{{a, []Change{{Source: "a.c", New: object(t, cc, main)}}}, {b, []Change{{Source: "a.c", New: object(t, cc, library)}}}})
			for _, p := range ps {
				p.Spend()
				p.Commit()
			}
			return err
		}
		if err := save(one, one); err != nil {
			t.Fatal(err)
		}
		if err := save(two, two); err != nil {
			t.Fatal(err)
		}
		if err := save(old, two); err != nil {
			t.Fatal(err)
		}
		refusal(t, save(old, one), "n lead to the copy of the program, which doesn't have it any more")
	})
}

func TestSharedArrives(t *testing.T) {
	const old, new = "void *f(void) { return 0; }", "__attribute__((weak)) int n; void *f(void) { return &n; }"
	each(t, func(t *testing.T, goos string, cc []string) {
		a, b := oneAndTwo(t, goos, cc, old, new)
		ps, err := a.Link([]Change{{Source: "a.c", New: object(t, cc, new)}})
		if err != nil {
			t.Fatal(err)
		}
		ps.Spend()
		ps.Commit()
		b.New = true
		for range 2 {
			_, err = Link([]Part{{a, nil}, {b, nil}})
			refusal(t, err, "n of their own, and a new build would have only one")
		}
		b.Scope = Opened
		if _, err := Link([]Part{{a, nil}, {b, nil}}); err != nil {
			t.Errorf("a plug-in that the loader gives a copy of its own: %v", err)
		}
	})
}

// A new thread-local variable of the program is that of a library, if it has one.
func TestSharedThreadLocal(t *testing.T) {
	const old, new = "void *f(void) { return 0; }", "__attribute__((weak)) __thread int n = 3; void *f(void) { return &n; }"
	for _, cc := range compilers()["linux"] {
		t.Run(cc[0], func(t *testing.T) {
			a, b := oneAndTwo(t, "linux", cc, old, new)
			a.TLSModule, b.TLSModule = 1, 7
			a.Lookup = func(name string) (uint64, error) { return map[string]uint64{"__tls_get_addr": 9 << 20}[name], nil }
			b.Globals["n"].TLS, b.Globals["n"].Addr = true, 24
			p, err := a.Link([]Change{{Source: "a.c", New: object(t, cc, new)}})
			if err == nil {
				t.Fatalf("alone, the program has no place for it: %+v", p)
			}
			a.Lookup = func(string) (uint64, error) { return 9 << 20, nil }
			ps, err := Link([]Part{{a, []Change{{Source: "a.c", New: object(t, cc, new)}}}, {b, nil}})
			if err != nil {
				t.Fatal(err)
			}
			if d := ps[0].Data; !strings.Contains(string(d), string(append(le.AppendUint64(nil, 7), le.AppendUint64(nil, 24)...))) {
				t.Errorf("the program doesn't use the library's: % x", d)
			}
		})
	}
}
