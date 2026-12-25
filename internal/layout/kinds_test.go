package layout

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const kinds = `
struct Plain { int x; PLAIN };
struct Text { char *p; ~Text(); TEXT };
struct Row { Plain cells[2]; int n; };
enum Color { COLORS };
enum class Mode : unsigned char { MODES };
enum Unused { UNUSED };
enum { STEPS } step, steps[2];
typedef enum { STATES } State;
struct Machine { State state; } machine;
struct ALIGN Pair { MEMBER long a, b; } pair;
struct Bits { unsigned a : 3; BITS };
struct Pen { Color *color; };
Plain plain; Row row; Pen pen; Mode mode; Bits bits;
Text *text;
int use(Plain p, Text *t, Row r, Unused u) { delete[] t; return p.x + r.n + (int)u + (int)step + (int)steps[1]; }
`

func TestRenumbered(t *testing.T) {
	enum := func(names string) string {
		var out []string
		for i, n := range strings.Fields(names) {
			out = append(out, n+"="+strconv.Itoa(i))
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ was, is, want string }{
		{"IDLE BUSY", "IDLE WARM BUSY", "BUSY was 1 and is 2 now"},
		{"IDLE BUSY", "IDLE BUSY WARM", ""},
		{"IDLE BUSY STATE_COUNT", "IDLE BUSY WARM STATE_COUNT", ""},
		{"IDLE BUSY STATE_COUNT", "IDLE WARM BUSY STATE_COUNT", "BUSY was 1 and is 2 now"},
		{"IDLE BUSY STATE_COUNT", "IDLE STATE_COUNT WARM", "STATE_COUNT was 2 and is 1 now"},
		{"A B kNumStates", "A B C kNumStates", ""},
		{"A B NUM_STATES", "A B C NUM_STATES", ""},
		{"A B Last", "A B C Last", ""},
		{"A B __A_MAX", "A B C __A_MAX", ""},
		{"FIRST SECOND LAST", "FIRST SECOND THIRD LAST", "LAST was 2 and is 3 now"},
		{"MIN MEAN MAX", "MIN MEAN MEDIAN MAX", "MAX was 2 and is 3 now"},
		{"SUM COUNT", "SUM MEAN COUNT", "COUNT was 1 and is 2 now"},
		{"TOKEN_STR TOKEN_NUM", "TOKEN_STR TOKEN_ID TOKEN_NUM", "TOKEN_NUM was 1 and is 2 now"},
		{"CAPS NUM_LOCK", "CAPS SHIFT NUM_LOCK", "NUM_LOCK was 1 and is 2 now"},
		{"BODY END", "BODY TAIL END", "END was 1 and is 2 now"},
		{"NAME SIZE", "NAME DATE SIZE", "SIZE was 1 and is 2 now"},
		{"A CLIMAX", "A B CLIMAX", "CLIMAX was 1 and is 2 now"},
		{"A Account", "A B Account", "Account was 1 and is 2 now"},
	} {
		if got := Renumbered(enum(c.was), enum(c.is), true); got != c.want {
			t.Errorf("%s to %s: %q, want %q", c.was, c.is, got, c.want)
		}
	}
}

func TestKinds(t *testing.T) {
	compilers := [][]string{{"c++"}, {"c++", "-gdwarf-4"}}
	if cxx := os.Getenv("CXX"); cxx != "" {
		compilers = append(compilers, []string{cxx})
	}
	if _, err := exec.LookPath("clang"); err == nil {
		compilers = append(compilers, []string{"clang", "-target", "arm64-apple-macos13"}, []string{"clang", "-target", "x86_64-linux-gnu"}, []string{"clang", "-target", "x86_64-linux-gnu", "-gdwarf-4"})
	}
	defaults := map[string]string{"ALIGN": "", "MEMBER": "", "PLAIN": "", "TEXT": "", "COLORS": "RED, BLUE, LAST", "MODES": "OFF, ON", "UNUSED": "NONE, ONE", "STEPS": "FIRST, SECOND, THIRD", "STATES": "IDLE, BUSY, GONE", "BITS": "unsigned b : 3, c : 4;"}
	for _, c := range compilers {
		t.Run(strings.Join(c, " "), func(t *testing.T) {
			read := func(name, value string) Types {
				dir := t.TempDir()
				in, out := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "a.o")
				src := kinds
				for n, v := range defaults {
					if n == name {
						v = value
					}
					src = strings.Replace(src, n, v, 1)
				}
				if err := os.WriteFile(in, []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
				args := slices.Concat([]string{"-g"}, c[1:], []string{"-std=c++11", "-c", in, "-o", out})
				if b, err := exec.Command(c[0], args...).CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, b)
				}
				types, _, err := Read(out, os.ReadFile)
				if err != nil {
					t.Fatal(err)
				}
				return types
			}
			first := read("", "")
			gone := maps.Clone(first)
			delete(gone, "enum Color")
			delete(gone, "kind of Text")
			if got := Changed(After(first, gone), read("COLORS", "BLUE, RED, LAST")); !slices.Equal(got, []string{"enum Color"}) {
				t.Errorf("an enum that wasn't used for a while: %q", got)
			}
			for _, c := range []struct{ name, value, want string }{
				{"PLAIN", "~Plain();", "kind of Plain, kind of Row"},
				{"PLAIN", "Plain() {} Plain(const Plain &p) { x = p.x; }", "kind of Plain, kind of Row"},
				{"PLAIN", "Plain(); ~Plain() = default; int f();", ""},
				{"PLAIN", "Plain() {} Plain(const Plain &, int); void Copy(const Plain &);", ""},
				{"TEXT", "Text(); Text(const Text &);", ""},
				{"COLORS", "RED, GREEN, BLUE, LAST", "enum Color"},
				{"COLORS", "RED, BLUE, GREEN, LAST", ""},
				{"COLORS", "RED, BLUE, LAST, GREEN", ""},
				{"MODES", "ON, OFF", "enum Mode"},
				{"MODES", "OFF, WARM, ON", "enum Mode"},
				{"UNUSED", "ONE, NONE", ""},
				{"STEPS", "SECOND, FIRST, THIRD", "enum of an array, enum of step"},
				{"STATES", "BUSY, IDLE, GONE", "enum State"},
				{"BITS", "unsigned c : 4, b : 3;", "Bits"},
				{"ALIGN", "alignas(16)", "Pair"},
				{"MEMBER", "alignas(16)", "Pair"},
				{"BITS", "unsigned : 1, b : 3, c : 4;", "Bits"},
			} {
				if got := strings.Join(Changed(first, read(c.name, c.value)), ", "); got != c.want {
					t.Errorf("%s=%s: %q changed, want %q", c.name, c.value, got, c.want)
				}
			}
		})
	}
}
