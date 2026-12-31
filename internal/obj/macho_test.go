package obj

import (
	"bytes"
	"encoding/binary"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func forMac(t *testing.T, ext, text string, flags ...string) *File {
	t.Helper()
	for name, cc := range map[string]string{"CC": "clang", "CXX": "clang++"} {
		path, err := exec.LookPath(cc)
		if err != nil {
			t.Skip("only clang compiles for a Mac")
		}
		t.Setenv(name, path)
	}
	return compile(t, ext, text, append(flags, "-target", "arm64-apple-macos13")...)
}

func TestMachONames(t *testing.T) {
	f := forMac(t, ".c", `
int loop(void) { static int count = 5; return count++; }
int Later(void) { static int size; return size++; }
int walk(void) { static int count = 5; return count++; }
`, "-O0")
	for _, n := range []string{"_loop.count@", "_Later.size@", "_walk.count@", "_loop", "_Later"} {
		found := false
		for d := range f.Defs {
			found = found || strings.HasPrefix(d, n)
		}
		if !found && f.Defs[strings.TrimSuffix(n, "@")] == nil {
			t.Errorf("no %s in %v", n, f.Defs)
		}
	}
}

// With these flags, or in an unusual frame, clang describes how to unwind a
// function in __eh_frame only.
func TestMachOUnwind(t *testing.T) {
	const code = `
int g(int);
struct S { ~S(); };
int plain(int x) { char b[64]; for (int i = 0; i < 64; i++) b[i] = x; return g(b[x]) + 1; }
int cleans(int x) { S s; return g(x); }
int catches(int x) { try { return g(x); } catch (int) { return 1; } }
int leaf(int x) { return x + 1; }
`
	le := binary.LittleEndian
	for _, level := range []string{"-O0", "-O2"} {
		for _, flag := range []string{"-fno-omit-frame-pointer", "-fomit-frame-pointer", "-fasynchronous-unwind-tables", "-mbranch-protection=standard"} {
			f := forMac(t, ".cpp", code, level, flag)
			for name, table := range map[string]bool{"__Z5plaini": false, "__Z6cleansi": true, "__Z7catchesi": true} {
				a := f.Defs[name].Atom
				if len(f.Frames[a]) != 1 || a.NoUnwind {
					t.Errorf("%s %s: %d entries for %s", level, flag, len(f.Frames[a]), name)
					continue
				}
				fr := f.Frames[a][0]
				catch, handler := false, false
				for _, r := range fr.FDE.Relocs {
					catch = catch || r.Off == 25 && r.Sym.Atom != nil && r.Sym.Atom.Section == "__gcc_except_tab"
				}
				for _, r := range fr.CIE.Relocs {
					handler = handler || r.Sym.Name == "___gxx_personality_v0"
				}
				if size := le.Uint64(fr.FDE.Data[16:]); size != a.Size || fr.FDE.Relocs[0].Sym.Atom != a || catch != table || handler != table {
					t.Errorf("%s %s: %s has %d of %d bytes, table %v, handler %v", level, flag, name, size, a.Size, catch, handler)
				}
				if int(le.Uint32(fr.FDE.Data))+4 != len(fr.FDE.Data) || !bytes.Contains(fr.FDE.Data[25:], []byte{0x80 | 30, 1}) { // where the return address is
					t.Errorf("%s %s: %s has the record %x", level, flag, name, fr.FDE.Data)
				}
			}
			long := forMac(t, ".cpp", strings.Replace(code, "catch (int)", "catch (long)", 1), level, flag)
			for name, same := range map[string]bool{"__Z7catchesi": false, "__Z6cleansi": true, "__Z4leafi": true} {
				if got := f.Fingerprint(f.Defs[name].Atom) == long.Fingerprint(long.Defs[name].Atom); got != same {
					t.Errorf("%s %s: %s catches another type, the same is %v", level, flag, name, got)
				}
			}
		}
	}
	// This one signs with the other key, which its CIE says.
	const other = "-mbranch-protection=pac-ret+b-key"
	f, long := forMac(t, ".cpp", code, "-O0", other), forMac(t, ".cpp", strings.Replace(code, "catch (int)", "catch (long)", 1), "-O0", other)
	a := f.Defs["__Z7catchesi"].Atom
	if !a.NoUnwind || len(f.Frames[a]) > 0 || f.Fingerprint(a) == long.Fingerprint(long.Defs["__Z7catchesi"].Atom) {
		t.Errorf("unknown unwind information: %v, %v", a.NoUnwind, f.Frames[a])
	}
	f = forMac(t, ".cpp", code+"int calls(int x) { try { return plain(x); } catch (int) { return 1; } }", "-O0", other)
	if w := f.Ways(f.Defs["__Z5callsi"].Atom); w["__Z5plaini"] != Unclear {
		t.Errorf("exceptions with unknown unwind information: %v", w)
	}
}

// With -O3, clang makes one variable of a file's static ones. The name says
// what is in it, so another one can't get its place.
func TestMergedGlobals(t *testing.T) {
	const text = `
static int first = 1, second = 2;
static long zero, other;
int work(int x) { first += x; second += first; zero += second; other += zero; return first + second + zero + other; }
int next(int x) { first -= x; second -= first; zero -= second; other -= zero; return first + second + zero + other; }
`
	names := func(text string) (out []string) {
		f := forMac(t, ".c", text, "-O3")
		for _, a := range f.Atoms {
			if strings.Contains(a.Name(), "Merged") {
				out = append(out, a.Name())
			}
		}
		slices.Sort(out)
		return out
	}
	was := names(text)
	if want := []string{"__MergedGlobals@first+0:4,second+4:4", "__MergedGlobals@zero+0:8,other+8:8"}; !slices.Equal(was, want) {
		t.Fatalf("%q, want %q", was, want)
	}
	flag := strings.NewReplacer("static long zero,", "static int flag; static long zero,", "int work(int x) {", "int ask(void) { return flag ? 7 : 3; } int work(int x) { flag = 1;")
	if is := names(flag.Replace(text)); len(is) != 2 || !strings.Contains(is[0]+is[1], "flag+") || !strings.Contains(is[0]+is[1], ":1") {
		t.Errorf("a flag that fits into a byte: %q", is)
	}
	if is := names(strings.Replace(text, "first += x;", "first += x * 3;", 1)); !slices.Equal(is, was) {
		t.Errorf("another body: %q", is)
	}
	if is := names(strings.ReplaceAll(text, "second", "third")); slices.Equal(is, was) {
		t.Errorf("another variable: %q", is)
	}
	for _, c := range []struct {
		in   []mergedPart
		size uint64
		want string
	}{
		{[]mergedPart{{"b", 8, 4}, {"a", 0, 4}}, 12, "a+0:4,b+8:4"},
		{[]mergedPart{{"a", 0, 4}, {"b", 12, 4}}, 16, ""},
		{[]mergedPart{{"a", 0, 8}, {"b", 4, 4}}, 8, ""},
		{[]mergedPart{{"a", 0, 4}}, 12, ""},
		{nil, 8, ""},
	} {
		if got := contents(c.in, c.size); got != c.want {
			t.Errorf("%v in %d bytes: %q, want %q", c.in, c.size, got, c.want)
		}
	}
}
