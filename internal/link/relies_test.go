package link

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestRelies(t *testing.T) {
	const text = `
extern "C" int printf(const char *, ...);
int outside(int);
struct A { ~A(); int n = 1; };
A::~A() { printf("x"); }
static int leaf(int n) { return n + 1; }
static int alone(int n) { return n + 2; }
int between(int n) { return leaf(n) + printf("y"); }
static int loud(int n) { return outside(n) + 1; }
int caller() { A a; printf("z"); return between(1) + loud(1) + alone(1); }
static int plain(int n) { return leaf(n); }
int other() { return plain(1); }
`
	gcc := runtime.GOARCH == "amd64" && slices.ContainsFunc(build(t, text).Makers, func(s string) bool { return strings.HasPrefix(s, "GCC") })
	for _, c := range []struct {
		name, old, new, of, known, why string
		gcc                            bool // only it relies on that
	}{
		{"a number", "n + 1;", "n + 3;", "leaf", "", "", false},
		{"exceptions", "return n + 1;", "return outside(n);", "leaf", "plain between", "caller may have to handle exceptions of leaf", false},
		{"all are known", "return n + 1;", "return outside(n);", "leaf", "plain between caller other", "", false},
		{"it had them before", "outside(n) + 1", "outside(n) + 2", "loud", "", "", false},
		{"none in C", "return n + 2;", "return printf(\"a\");", "alone", "", "", false},
		{"a throw", "return n + 1;", "if (n) throw 1; return 2;", "leaf", "plain between other", "caller may have to handle exceptions of leaf", false},
		{"the stack", "return n + 1;", "return printf(\"a\");", "leaf", "between caller", "plain may have to align the stack for leaf", true},
	} {
		was, now := build(t, text), build(t, strings.Replace(text, c.old, c.new, 1))
		symbols := map[string]string{}
		for n := range was.Defs {
			for _, f := range []string{"leaf", "alone", "between", "loud", "caller", "plain", "other"} {
				if strings.Contains(n, f) && !strings.Contains(n, ".") {
					symbols[f] = n
				}
			}
		}
		why := Relies(was, now, []string{symbols[c.of]}, func(n string) bool {
			return slices.ContainsFunc(strings.Fields(c.known), func(k string) bool { return symbols[k] == n })
		})
		for f, n := range symbols {
			why = strings.ReplaceAll(why, n, f)
		}
		if c.gcc && !gcc {
			c.why = ""
		}
		if why != c.why {
			t.Errorf("%s: got %q, wanted %q", c.name, why, c.why)
		}
	}
}
