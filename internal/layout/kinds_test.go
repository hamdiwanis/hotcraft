package layout

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const kinds = `
struct Plain { int x; };
struct Row { Plain cells[2]; int n; };
enum Color { COLORS };
enum class Mode : unsigned char { MODES };
enum Unused { UNUSED };
enum { STEPS } step, steps[2];
typedef enum { STATES } State;
struct Machine { State state; } machine;
struct Bits { unsigned a : 3; BITS };
struct Pen { Color *color; };
Plain plain; Row row; Pen pen; Mode mode; Bits bits;
int use(Plain p, Row r, Unused u) { return p.x + r.n + (int)u + (int)step + (int)steps[1]; }
`

func TestKinds(t *testing.T) {
	compilers := [][]string{{"c++"}, {"c++", "-gdwarf-4"}}
	if cxx := os.Getenv("CXX"); cxx != "" {
		compilers = append(compilers, []string{cxx})
	}
	if _, err := exec.LookPath("clang"); err == nil {
		compilers = append(compilers, []string{"clang", "-target", "arm64-apple-macos13"}, []string{"clang", "-target", "x86_64-linux-gnu"}, []string{"clang", "-target", "x86_64-linux-gnu", "-gdwarf-4"})
	}
	defaults := map[string]string{"COLORS": "RED, BLUE, LAST", "MODES": "OFF, ON", "UNUSED": "NONE, ONE", "STEPS": "FIRST, SECOND, THIRD", "STATES": "IDLE, BUSY, GONE", "BITS": "unsigned b : 3, c : 4;"}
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
				types, err := Read(out)
				if err != nil {
					t.Fatal(err)
				}
				return types
			}
			first := read("", "")
			gone := maps.Clone(first)
			delete(gone, "enum Color")
			if got := Changed(After(first, gone), read("COLORS", "BLUE, RED, LAST")); !slices.Equal(got, []string{"enum Color"}) {
				t.Errorf("an enum that wasn't used for a while: %q", got)
			}
			for _, c := range []struct{ name, value, want string }{
				{"COLORS", "RED, GREEN, BLUE, LAST", "enum Color"},
				{"COLORS", "RED, BLUE, GREEN, LAST", ""},
				{"COLORS", "RED, BLUE, LAST, GREEN", ""},
				{"MODES", "ON, OFF", "enum Mode"},
				{"UNUSED", "ONE, NONE", ""},
				{"STEPS", "SECOND, FIRST, THIRD", "enum of an array, enum of step"},
				{"STATES", "BUSY, IDLE, GONE", "enum State"},
				{"BITS", "unsigned c : 4, b : 3;", "Bits"},
				{"BITS", "unsigned : 1, b : 3, c : 4;", "Bits"},
			} {
				if got := strings.Join(Changed(first, read(c.name, c.value)), ", "); got != c.want {
					t.Errorf("%s=%s: %q changed, want %q", c.name, c.value, got, c.want)
				}
			}
		})
	}
}
