package obj

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

const edited = `
#include <cstdio>
#include <functional>
#include <stdexcept>
int elsewhere(int); int new_one(int);
struct Shape { virtual int area(int x) { return x * 3; } int plain(int x) { return x; } int out(int x); };
int Shape::out(int x) { return x + 4; }
static int hidden(int x) { return x * 2; }
inline int shared(int x) { return x + 1; }
template <class T> T twice(T x) { return x + x; }
extern const int limit; const int limit = 10;
int counter = 5;
int step(int x) { static int calls = hidden(3); return ++calls + hidden(x) + shared(x) + twice(x) + limit; }
int risky(int x) { try { return elsewhere(x); } catch (const std::runtime_error &e) { return 1; } }
std::function<int(int)> make(int a) { return [a](int x) { return x + a; }; }
Shape *shape() { return new Shape; }
int text() { return std::printf("one %d\n", counter); }
int other() { return std::printf("two\n"); }
__attribute__((weak)) int weak(int x) { return x; }
int twin(int x) { return x; }
extern "C" int alias(int) __attribute__((alias("_Z4twini")));
int main() { return step(1); }
`

// gcc has a file call its own functions by another name.
func TestEditedCalled(t *testing.T) {
	const text = "int f(int x) { return x + 1; }\nint g(int x) { return x * 5; }\n"
	in := func(text string) *File {
		return compile(t, ".cpp", text, "-O0", "-fPIC", "-fno-semantic-interposition")
	}
	calls := strings.Replace(text, "x * 5", "f(x) * 5", 1)
	for _, c := range []struct{ was, is, names string }{
		{calls, strings.Replace(calls, "x + 1", "x + 2", 1), "_Z1fi"},
		{text, calls, "_Z1gi"},
		{calls, text, "_Z1gi"},
	} {
		names, ok := Edited(in(c.was), in(c.is), func(string) bool { return false })
		if !ok || len(names) != 1 || !strings.HasSuffix(names[0], c.names) {
			t.Errorf("%q: %q %v", c.is, names, ok)
		}
	}
}

func TestEdited(t *testing.T) {
	edited := edited
	if runtime.GOOS == "darwin" { // it has no aliases
		edited = strings.Replace(edited, `extern "C" int alias(int) __attribute__((alias("_Z4twini")));`, "", 1)
	}
	merge := "-fmerge-constants" // as hcc has it for gcc
	if isClang(t) {
		merge = "-O0"
	}
	base := compile(t, ".cpp", edited, "-O0", merge)
	for _, c := range []struct {
		was, is string
		names   string
		ok      bool
	}{
		{"x * 2", "x * 2", "", true},
		{"int counter", "\n\nint counter", "", true},
		{"hidden(int x) { return x * 2", "hidden(int x) { return x * 5", "_ZL6hiddeni", true},
		{"return x + 4", "return x + 5", "_ZN5Shape3outEi", true},
		{"one %d", "a first %d", "_Z4textv", true},
		{"one %d", "two\\n%d", "_Z4textv", true},
		{"return ++calls", "return 7 + ++calls", "_Z4stepi", true},
		{"return elsewhere(x)", "return 2 * elsewhere(x)", "_Z5riskyi", true},
		{"return ++calls", "return elsewhere(4) + ++calls", "_Z4stepi", true},
		{"x + 4", "new_one(x)", "_ZN5Shape3outEi", true},
		{"x + 4", "newer(x)", "", false},
		{"x * 3", "x * 4", "", false},
		{"{ return x + 1; }", "{ return x + 2; }", "", false},
		{"x + x", "x + x + x", "", false},
		{"limit = 10", "limit = 11", "", false},
		{"counter = 5", "counter = 6", "", false},
		{"hidden(3)", "hidden(4)", "", false},
		{"runtime_error &", "logic_error &", "", false},
		{"int risky(int x) { try", "int risky(int x) { Shape s; try", "_Z5riskyi", true},
		{"return x + a", "return x - a", "", false},
		{"[a](int x) { return x + a", "[a](int x) { return x - a * 2", "", false},
		{"weak(int x) { return x", "weak(int x) { return x + 1", "", false},
		{"twin(int x) { return x", "twin(int x) { return x + 1", "", false},
		{"step(1)", "step(2)", "", false},
		{"int counter", "int more; int counter", "", false},
		{"int text()", "int more() { return 1; }\nint text()", "", false},
		{"int text()", "__attribute__((constructor)) static void more() {}\nint text()", "", false},
		{"static int hidden(int x) {", "int hidden(int x) {", "", false},
		{"&e) { return 1", "&e) { return 1; } catch (int) { return 2", "", false},
	} {
		if runtime.GOOS == "darwin" && strings.HasPrefix(c.was, "twin(") {
			continue
		}
		if !strings.Contains(edited, c.was) {
			t.Fatalf("no %q", c.was)
		}
		text := strings.Replace(edited, c.was, c.is, 1)
		if strings.Contains(c.is, "newer") {
			text = "int newer(int);\n" + text
		}
		names, ok := Edited(base, compile(t, ".cpp", text, "-O0", merge), func(n string) bool { return strings.Contains(n, "new_one") })
		for i, n := range names {
			names[i] = strings.TrimPrefix(n, "_")
			if names[i][0] != '_' {
				names[i] = n
			}
		}
		if ok != c.ok || ok && !slices.Equal(names, strings.Fields(c.names)) {
			t.Errorf("%q: %q %v", c.is, names, ok)
		}
	}
}
