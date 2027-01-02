package debug

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/unity"
)

const before = `static int hidden = 5;
int shared = 6;
int same(int a) {
	return a + 1;
}
int changed(int a) {
	hidden += a;
	return a;
}
int last(int a) {
	return a - 1;
}
`

const after = `static int hidden = 5; int far(void);
int shared = 6;
int same(int a) {
	return a + 1;
}
int added(int n) {
	return n * 3;
}
int changed(int a) {
	int local = added(a);
	hidden += local;
	shared += local + far();
	return local;
}
int last(int a) {
	return a - 1;
}
`

const (
	code, data      = 0x7000000000, 0x7001000000
	hidden, shared  = 0x7002000000, 0x7002000010
	same, old, last = 0x7003000000, 0x7003000100, 0x7003000200
)

func compile(t *testing.T, cc []string, text string) *obj.File {
	t.Helper()
	dir := t.TempDir()
	src, out := filepath.Join(dir, "a.c"), filepath.Join(dir, "a.o")
	if err := os.WriteFile(src, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	args := append(append([]string{"-O0"}, cc[1:]...), "-g", "-ffunction-sections", "-fdata-sections", "-c", "a.c", "-o", out)
	if strings.Contains(strings.Join(cc, " "), "apple") {
		args = append(args, "-fno-stack-protector")
	} else {
		args = append(args, "-fPIC")
	}
	cmd := exec.Command(cc[0], args...)
	cmd.Dir = dir
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("%s: %v\n%s", strings.Join(cc, " "), err, msg)
	}
	f, err := obj.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func patch(t *testing.T, cc []string) *link.Patch {
	t.Helper()
	was, now := compile(t, cc, before), compile(t, cc, after)
	name := func(s string) string {
		if now.MachO {
			return "_" + s
		}
		return s
	}
	p := &link.Program{
		Globals: map[string]*link.Known{
			name("shared"): {Addr: shared, Size: 4}, name("same"): {Addr: same, Size: 32},
			name("changed"): {Addr: old, Size: 64}, name("last"): {Addr: last, Size: 32},
		},
		Locals:  map[string]map[string]*link.Known{"a.c": {name("hidden"): {Addr: hidden, Size: 4}}},
		Objects: map[string]*obj.File{}, Partial: map[string]bool{},
		Lookup: func(n string) (uint64, error) { return map[string]uint64{name("far"): 1 << 20}[n], nil },
		Page:   0x4000, Code: code, CodeEnd: code + 1<<20, DataAt: data, DataEnd: data + 1<<20, JumpSize: 4,
	}
	p.Baseline("a.c", was)
	out, err := p.Link([]link.Change{{Source: "a.c", New: now}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Redirects) != 1 || len(out.Loaded) != 1 {
		t.Fatalf("%d jumps, code from %d files", len(out.Redirects), len(out.Loaded))
	}
	return out
}

func TestObject(t *testing.T) {
	for _, cc := range [][]string{
		{"gcc", "-gdwarf-5"}, {"gcc", "-gdwarf-4"}, {"clang", "-gdwarf-5"}, {"clang", "-gdwarf-4"},
		{"clang", "-target", "arm64-apple-macos13", "-gdwarf-4"}, {"clang", "-target", "arm64-apple-macos13", "-gdwarf-5"},
	} {
		t.Run(strings.Join(cc, " "), func(t *testing.T) {
			mac := len(cc) > 2
			if _, err := exec.LookPath(cc[0]); err != nil {
				t.Skip(err)
			}
			if !mac && (runtime.GOOS != "linux" || runtime.GOARCH != "amd64") {
				t.Skip("another object format")
			}
			p := patch(t, cc)
			b, err := Object(p, p.Loaded[0], []uint64{0x7004000000})
			if err != nil {
				t.Fatal(err)
			}
			e, err := elf.NewFile(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			syms, err := e.Symbols()
			if err != nil {
				t.Fatal(err)
			}
			at := map[string]uint64{}
			for _, s := range syms {
				at[s.Name] = s.Value
			}
			if at["changed"] != p.Redirects[0].To || at["added"] < code || at["same"] != 0 {
				t.Errorf("symbols: %#x", at)
			}
			if s := e.Section(".eh_frame"); s == nil || s.Addr != p.Unwind {
				t.Errorf("no unwind table: %v", s)
			}
			if s := e.Section(".plt"); s == nil || s.Addr != 0x7004000000 {
				t.Errorf("no steps: %v", s)
			}
			if s := e.Section(".stub0"); s == nil || !slices.Equal(p.Loaded[0].Stubs, []uint64{s.Addr}) || at["stub"] != s.Addr {
				t.Errorf("the call of far() goes through %#x: %v", p.Loaded[0].Stubs, s)
			}
			d, err := e.DWARF()
			if err != nil {
				t.Fatal(err)
			}
			for r := d.Reader(); ; {
				x, err := r.Next()
				if err != nil {
					t.Fatal(err)
				}
				if x == nil {
					break
				}
				name, _ := x.Val(dwarf.AttrName).(string)
				loc, _ := x.Val(dwarf.AttrLocation).([]byte)
				low, _ := x.Val(dwarf.AttrLowpc).(uint64)
				switch {
				case x.Tag == dwarf.TagCompileUnit:
					ranges, err := d.Ranges(x)
					if ranges = slices.DeleteFunc(ranges, func(r [2]uint64) bool { return r[0] == r[1] }); err != nil || len(ranges) == 0 && cc[0] == "gcc" {
						t.Errorf("the file is at %#x, %v", ranges, err)
					}
					for _, r := range ranges {
						if !slices.ContainsFunc(p.Loaded[0].Pieces, func(a link.Piece) bool { return r[0] >= a.Addr && r[1] <= a.Addr+a.Size }) {
							t.Errorf("%#x isn't code of the patch", r)
						}
					}
				case x.Tag == dwarf.TagSubprogram && low != at[name]:
					t.Errorf("%s is at %#x, want %#x", name, low, at[name])
				case name == "hidden" || name == "shared":
					want := uint64(hidden)
					if name == "shared" {
						want = shared
					}
					if len(loc) == 2 && loc[0] == 0xa1 { // DW_OP_addrx
						s, _ := e.Section(".debug_addr").Data()
						loc = append([]byte{3}, s[8+8*int(loc[1]):][:8]...)
					}
					if len(loc) != 9 || binary.LittleEndian.Uint64(loc[1:]) != want {
						t.Errorf("%s is at % x, want %#x", name, loc, want)
					}
				}
			}
			for name, lines := range map[string][2]int{"added": {6, 8}, "changed": {9, 14}} {
				for off, last := uint64(0), 0; off < 16; off += 4 {
					file, line := Line(b, at[name]+off)
					if filepath.Base(file) != "a.c" || line < max(lines[0], last) || line > lines[1] {
						t.Errorf("%s+%d is %s:%d", name, off, file, line)
					}
					last = line
				}
			}
			if file, line := Line(b, same); file != "" || line != 0 {
				t.Errorf("a function that wasn't loaded is at %s:%d", file, line)
			}
		})
	}
}

// New code can be from a compile of only a part of a unity file. In Mach-O, the lines of all
// its functions count from the first, which may not be loaded.
func TestObjectOfPart(t *testing.T) {
	const mark = "void " + unity.Mark + "(void) __attribute__((noreturn));\n"
	const other = "static int other(int n) { return n; }\nint third(void) { return other(3); }\n"
	const main = "static int ratio(int a, int b);\nint first(void) { return ratio(6, 3) + other(1); }\nstatic int ratio(int a, int b) { return a / b; }\n"
	now := strings.Replace(main, "return a / b;", "\n\tint half = a / b;\n\treturn half;\n", 1)
	scan, ok := unity.Scan(other)
	if !ok {
		t.Fatal("it can't be read")
	}
	rest := scan.Without(unity.Body, func(int) bool { return true })
	for _, cc := range [][]string{{"gcc"}, {"clang"}, {"clang", "-target", "arm64-apple-macos13", "-gdwarf-4"}, {"clang", "-target", "arm64-apple-macos13", "-gdwarf-5"}} {
		t.Run(strings.Join(cc, " "), func(t *testing.T) {
			mac := len(cc) > 2
			if !mac && (runtime.GOOS != "linux" || runtime.GOARCH != "amd64") {
				t.Skip("another object format")
			}
			file := func(a, b string) *obj.File {
				return compile(t, cc, mark+"#line 1 \"/p/a.c\"\n"+a+"\n#line 1 \"/p/b.c\"\n"+b)
			}
			whole := file(other, main)
			name := func(s string) string { return s }
			if mac {
				name = func(s string) string { return "_" + s }
			}
			whole.Places = map[string]obj.Place{name("first"): {File: "/p/b.c"}, name("ratio"): {File: "/p/b.c"}}
			next, names, why := whole.Graft(obj.Part{Was: file(rest, main), Is: file(rest, now), Mark: unity.Mark, Source: "/p/b.c"})
			if why != "" || !slices.Equal(names, []string{name("ratio")}) {
				t.Fatalf("changed %v: %s", names, why)
			}
			p := &link.Program{
				Globals: map[string]*link.Known{name("first"): {Addr: same, Size: 64}, name("third"): {Addr: last, Size: 64}},
				Locals:  map[string]map[string]*link.Known{"a.c": {name("ratio"): {Addr: old, Size: 64}, name("other"): {Addr: shared, Size: 64}}},
				Objects: map[string]*obj.File{}, Partial: map[string]bool{},
				Lookup: func(string) (uint64, error) { return 0, nil },
				Page:   0x4000, Code: code, CodeEnd: code + 1<<20, DataAt: data, DataEnd: data + 1<<20, JumpSize: 4,
			}
			p.Baseline("a.c", whole)
			out, err := p.Link([]link.Change{{Source: "a.c", New: next}})
			if err != nil || len(out.Redirects) != 1 || len(out.Loaded) != 1 {
				t.Fatalf("%v, %+v", err, out)
			}
			b, err := Object(out, out.Loaded[0], nil)
			if err != nil {
				t.Fatal(err)
			}
			seen := map[int]bool{}
			for off := uint64(0); off < 32; off += 4 {
				if file, line := Line(b, out.Redirects[0].To+off); file != "/p/b.c" && file != "" || line != 0 && (line < 3 || line > 6) {
					t.Errorf("ratio+%d is %s:%d", off, file, line)
				} else {
					seen[line] = true
				}
			}
			if !seen[3] || !seen[4] {
				t.Errorf("lines of ratio: %v", seen)
			}
			e, err := elf.NewFile(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			d, err := e.DWARF()
			if err != nil {
				t.Fatal(err)
			}
			for r := d.Reader(); ; {
				x, err := r.Next()
				if err != nil {
					t.Fatal(err)
				} else if x == nil {
					break
				}
				if low, _ := x.Val(dwarf.AttrLowpc).(uint64); x.Tag == dwarf.TagSubprogram && x.Val(dwarf.AttrName) == "ratio" && low != out.Redirects[0].To {
					t.Errorf("ratio is at %#x, want %#x", low, out.Redirects[0].To)
				}
			}
		})
	}
}

// A parameter that is in a register has a list of places, which counts from the
// start of the object's code in Mach-O.
func TestPlacesOptimised(t *testing.T) {
	cc := []string{"clang", "-target", "arm64-apple-macos13", "-gdwarf-5", "-O2"}
	if _, err := exec.LookPath(cc[0]); err != nil {
		t.Skip(err)
	}
	p := patch(t, cc)
	b, err := Object(p, p.Loaded[0], []uint64{0x7004000000})
	if err != nil {
		t.Fatal(err)
	}
	e, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	s := e.Section(".debug_loclists")
	if s == nil {
		t.Fatal("no places")
	}
	lists, err := s.Data()
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.DWARF()
	if err != nil {
		t.Fatal(err)
	}
	seen, low, high := 0, uint64(0), uint64(0)
	for r := d.Reader(); ; {
		x, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		if x == nil {
			break
		}
		if x.Tag == dwarf.TagSubprogram {
			low, _ = x.Val(dwarf.AttrLowpc).(uint64)
			size, _ := x.Val(dwarf.AttrHighpc).(int64)
			high = low + uint64(size)
		}
		f := x.AttrField(dwarf.AttrLocation)
		if f == nil || f.Class != dwarf.ClassLocListPtr && f.Class != dwarf.ClassLocList || low != p.Redirects[0].To {
			continue
		}
		at := int(binary.LittleEndian.Uint32(lists[12+4*int(f.Val.(uint64)):])) + 12
		if lists[at] != 8 { // DW_LLE_start_length
			t.Fatalf("a place of kind %d", lists[at])
		}
		from := binary.LittleEndian.Uint64(lists[at+1:])
		size, _ := binary.Uvarint(lists[at+9:])
		if from < low || size == 0 || from+size > high {
			t.Errorf("%v is somewhere in %#x+%d, not in %#x to %#x", x.Val(dwarf.AttrName), from, size, low, high)
		}
		seen++
	}
	if seen == 0 {
		t.Error("no variable has a list")
	}
}

// gcc describes these inside the function around them, where gdb looks for no addresses.
func TestInnerFunctions(t *testing.T) {
	const text = `struct S {
	int v;
	S(int);
	int get(int);
};
S::S(int a) {
	auto f = [](int made) {
		return made * 1000;
	};
	v = f(a);
}
int S::get(int a) {
	auto f = [this](int got) {
		return got * 1000 + v;
	};
	return f(a);
}
static int hidden(int a) {
	struct Local {
		int get(int less) {
			return less - 1000;
		}
	};
	return Local().get(a);
}
template <class T> T any(T a) {
	return [](T typed) {
		return typed + 1000;
	}(a);
}
int work(int a) {
	auto f = [](int more) {
		auto g = [](int deep) {
			return deep + 1000;
		};
		return g(more);
	};
	return f(a) + hidden(a) + any(a);
}
`
	inner := []string{"made", "got", "less", "typed", "deep"}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("another object format")
	}
	for _, cc := range [][]string{{"g++", "-gdwarf-5"}, {"g++", "-gdwarf-4"}, {"clang++", "-gdwarf-5"}, {"clang++", "-gdwarf-4"}} {
		for what, edit := range map[string]*strings.Replacer{
			"only them": strings.NewReplacer("1000", "2000"), "with the others": strings.NewReplacer("1000", "2000", "(a)", "(a + 1)"),
		} {
			t.Run(strings.Join(cc, " ")+" "+what, func(t *testing.T) {
				for _, tool := range []string{cc[0], "gdb"} {
					if _, err := exec.LookPath(tool); err != nil {
						t.Skip(err)
					}
				}
				was := compile(t, cc, text)
				p := &link.Program{
					Globals: map[string]*link.Known{}, Locals: map[string]map[string]*link.Known{"a.c": {}},
					Objects: map[string]*obj.File{}, Partial: map[string]bool{},
					Lookup: func(string) (uint64, error) { return 1 << 20, nil },
					Page:   0x4000, Code: code, CodeEnd: code + 1<<20, DataAt: data, DataEnd: data + 1<<20, JumpSize: 4,
				}
				for name, s := range was.Defs {
					k := &link.Known{Addr: same + uint64(s.Atom.Index)<<12, Size: s.Atom.Size}
					if s.Global {
						p.Globals[name] = k
					} else {
						p.Locals["a.c"][name] = k
					}
				}
				p.Baseline("a.c", was)
				out, err := p.Link([]link.Change{{Source: "a.c", New: compile(t, cc, edit.Replace(text))}})
				if err != nil {
					t.Fatal(err)
				}
				b, err := Object(out, out.Loaded[0], nil)
				if err != nil {
					t.Fatal(err)
				}
				file := filepath.Join(t.TempDir(), "a.elf")
				if err := os.WriteFile(file, b, 0o600); err != nil {
					t.Fatal(err)
				}
				args := []string{"-nx", "-batch", file}
				for _, a := range out.Loaded[0].Pieces {
					if a.Kind == obj.Text {
						at := fmt.Sprintf("*%#x", a.Addr+a.Size/2)
						args = append(args, "-ex", "info line "+at, "-ex", "info scope "+at)
					}
				}
				said, err := exec.Command("gdb", args...).CombinedOutput()
				if err != nil || strings.Contains(string(said), "No line number") {
					t.Errorf("gdb misses lines: %v\n%s", err, said)
				}
				for _, name := range inner {
					if n := strings.Count(string(said), "Symbol "+name+" is a "); n != 1 {
						t.Errorf("gdb knows %d of %s\n%s", n, name, said)
					}
				}
			})
		}
	}
}

func TestObjectLater(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("another object format")
	}
	p := patch(t, []string{"gcc"})
	path := p.Loaded[0].File.Path
	for _, change := range []func() error{
		func() error { return os.WriteFile(path+"2", []byte("other"), 0o600) },
		func() error { return os.Rename(path+"2", path) },
		func() error { return os.Remove(path) },
	} {
		if err := change(); err != nil {
			t.Fatal(err)
		}
		b, err := Object(p, p.Loaded[0], nil)
		if err != nil {
			t.Fatal(err)
		}
		e, err := elf.NewFile(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if syms, err := e.Symbols(); err != nil || len(syms) < 2 {
			t.Errorf("symbols: %v, %v", syms, err)
		}
		if _, err := os.Stat(path + "2"); err != nil && e.Section(".debug_info") != nil {
			t.Error("debug information of another file")
		}
	}
}

func TestThreadLocal(t *testing.T) {
	for in, want := range map[string]string{
		"\x0a\x0e\x01\x02\x03\x04\x05\x06\x07\x08\xe0": "\x89\x00\x03\x00\x00\x00\x00\x00\x00\x00\x00",
		"\x0a\x0e\x01\x02\x03\x04\x05\x06\x07\x08\x9b": "\x89\x00\x03\x00\x00\x00\x00\x00\x00\x00\x00",
		"\x0b\x0e\x01\x02\x03\x04\x05\x06\x07\x08\xe0": "\x0b\x0e\x01\x02\x03\x04\x05\x06\x07\x08\xe0",
	} {
		b := []byte(in)
		if threadLocal(b, 2); string(b) != want {
			t.Errorf("% x: % x", in, b)
		}
	}
}
