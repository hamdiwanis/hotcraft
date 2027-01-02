package obj

import (
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/wincc"
)

const forWindows = `
struct Hero { int x; virtual ~Hero(); virtual int go(int); };
Hero::~Hero() {}
int Hero::go(int a) { static int n = 4; return n += a; }
struct Guard { int v; Guard(int i) : v(i) {} ~Guard() { v = 0; } };
static int hidden = 3;
int zero;
Hero hero;
thread_local int mine = 2;
extern "C" int plain(int i) { return i + 1; }
const char *text() { return "hello"; }
const wchar_t *wide() { return L"wide"; }
int pick(int i) { switch (i) { case 0: return 5; case 1: return 7; case 2: return 11; case 3: return 13; case 4: return 17; case 5: return 9; } return 0; }
double half(double d) { return d * 0.5; }
int catches(Hero &h) { Guard k(3); try { h.go(3); if (h.x) throw 5; } catch (int e) { return e; } return hidden + mine + k.v; }
int last(int i) { return plain(i) * 2; }
`

// startsWith finds an atom by the start of its name, which goes on with its type.
func startsWith(f *File, name string) *Atom {
	for _, a := range f.Atoms {
		if slices.ContainsFunc(a.Names, func(s *Sym) bool { return s.Name == name || strings.HasPrefix(s.Name, name+"@") || name == "?"+s.Name }) {
			return a
		}
	}
	return nil
}

func TestWindows(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile func(name, source string, options ...string) string) {
		f, err := Open(compile("a.cpp", forWindows))
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			name   string
			kind   Kind
			size   uint64
			weak   bool
			unwind bool
		}{
			{"?go@Hero", Text, 0, false, false},
			{"?catches", Text, 0, false, true},
			{"?last", Text, 0, false, true},
			{"plain", Text, 0, false, false},
			{"??0Guard", Text, 0, true, false},
			{"?hidden", Data, 4, false, false},
			{"?zero", BSS, 4, false, false},
			{"?hero", BSS, 16, false, false},
			{"?mine", TLS, 4, false, false},
			{"?n@?1??go@Hero", Data, 4, false, false},
			{"??_7Hero", ROData, 0, true, false},
			{"??_R0?AUHero", Data, 0, true, false},
		} {
			a := startsWith(f, c.name)
			if a == nil {
				t.Errorf("no %s", c.name)
				continue
			}
			i := slices.IndexFunc(a.Names, func(s *Sym) bool {
				return strings.HasPrefix("?"+strings.TrimPrefix(s.Name, "?"), "?"+strings.TrimPrefix(c.name, "?"))
			})
			if a.Kind != c.kind || a.Size < c.size || a.Names[i].Weak != c.weak || c.unwind && len(f.Frames[a]) == 0 {
				t.Errorf("%s: kind %v, size %d, weak %v, %d frames", c.name, a.Kind, a.Size, a.Names[i].Weak, len(f.Frames[a]))
			}
		}
		if a := startsWith(f, "??_7Hero"); a != nil && !slices.ContainsFunc(a.Relocs, func(r Reloc) bool { return r.Kind == Abs64 && strings.HasPrefix(r.Sym.Name, "?go@Hero") }) {
			t.Error("the vtable has no go")
		}
		calls := func(from string, kind RelocKind, to string) {
			if a := startsWith(f, from); a == nil || !slices.ContainsFunc(a.Relocs, func(r Reloc) bool {
				return r.Kind == kind && r.Sym.Name != "" && strings.HasPrefix("?"+strings.TrimPrefix(r.Sym.Name, "?"), "?"+strings.TrimPrefix(to, "?")) && f.At(a, r, r.Sym) == 0
			}) {
				t.Errorf("%s doesn't refer to %s", from, to)
			}
		}
		calls("?last", Call32, "plain")
		calls("?catches", PCRel32, "?hidden")
		starts, blocks := 0, 0
		for _, a := range f.Atoms {
			if a.Kind == Init {
				starts++
			}
			if strings.HasPrefix(a.Name(), "?catches") || IsPart(a.Name()) {
				blocks += len(f.Frames[a])
			}
		}
		if starts == 0 || blocks != 3 {
			t.Errorf("%d pointers to what runs at the start, %d pieces of a function with a catch block and a cleanup", starts, blocks)
		}
	})
}

// A change shows in the function that has it, and in no other.
func TestWindowsChanges(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile func(name, source string, options ...string) string) {
		prints := func(source string) map[string]string {
			f, err := Open(compile("a.cpp", source))
			if err != nil {
				t.Fatal(err)
			}
			out := map[string]string{}
			for _, a := range f.Atoms {
				if n := a.Name(); n != "" && !IsPart(n) {
					out[n] = f.Fingerprint(a)
				}
			}
			return out
		}
		first := prints(forWindows)
		for _, c := range []struct{ old, new, want string }{
			{"", "", ""},
			{"int zero;", "int zero;\nint more(int i) { return i * 77; }\nconst char *another() { return \"more\"; }", ""},
			{`"hello"`, `"hullo"`, "?text"},
			{`L"wide"`, `L"wider"`, "?wide"},
			{"return 13", "return 14", "?pick"},
			{"d * 0.5", "d * 0.25", "?half"},
			{"catch (int e) { return e; }", "catch (int e) { return e + 1; }", "?catches"},
			{"catch (int e) { return e; }", "catch (unsigned e) { return e; }", "?catches"},
			{"n += a", "n += a + 1", "?go@Hero"},
			{"static int hidden = 3", "static int hidden = 4", "?hidden"},
			{"~Guard() { v = 0; }", "~Guard() { v = 1; }", "??1Guard"},
			{"plain(i) * 2", "plain(i) * 3", "?last"},
			{"virtual int go(int);", "virtual int go(int); virtual void stay() {}", "??_7Hero"},
		} {
			now := prints(strings.Replace(forWindows, c.old, c.new, 1))
			var got []string
			for n, p := range first {
				if now[n] != p {
					got = append(got, n)
				}
			}
			if len(got) > 1 || (len(got) == 1) != (c.want != "") || len(got) == 1 && !strings.HasPrefix("?"+strings.TrimPrefix(got[0], "?"), c.want) {
				t.Errorf("%s -> %s: %q changed, want %q", c.old, c.new, got, c.want)
			}
		}
	})
}
