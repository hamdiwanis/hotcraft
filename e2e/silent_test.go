package e2e

import (
	"runtime"
	"strings"
	"testing"
)

// gcc numbers the statics inside C functions through the file (n.0, n.1).
// Adding one before them must not cost the others their values.
func TestRenumberedStatics(t *testing.T) {
	t.Parallel()
	a := start(t)
	extra := func(name string) string {
		return "int " + name + "(void) {\n\tstatic int m = 3, n = 4;\n\treturn m++ + n++;\n}\n"
	}
	said := a.edit("util.c", "int c_next(void) {", "int c_last(void);\n"+extra("c_first")+"int c_next(void) {",
		"return next_id * 1000 + n;", "return next_id * 1000 + n + 0 * c_first() + 0 * c_last();",
		"const char *c_name(void)", extra("c_last")+"const char *c_name(void)")
	a.patched(said, "c_next")
	st := a.next()
	if !strings.HasPrefix(st["c"], itoa(7000+st.num("tick"))+"/") {
		t.Errorf("c_next's n lost its value: c=%s at tick %d", st["c"], st.num("tick"))
	}
}

// Lambdas are numbered within their function. An existing std::function
// must never end up running another lambda's body.
func TestLambdas(t *testing.T) {
	t.Parallel()
	a := start(t)
	a.want(a.next(), "callback", "606")
	a.patched(a.edit("main.cpp", "return base + x;", "return base + x * 2;"), "operator()(int) const", "*")
	a.want(a.next(), "callback", "612")
	said := a.edit("main.cpp", "// LAMBDAS", "auto first = [](int x) { return x - 1; };\n\tbase = first(base);")
	if !strings.Contains(said, "not patched") || !strings.Contains(said, "lambda") {
		t.Errorf("a lambda before another: %s", said)
	}
	a.edit("main.cpp", "auto first = [](int x) { return x - 1; };\n\tbase = first(base);", "// LAMBDAS")
	said = a.edit("main.cpp", "return [base](int x) { return base + x * 2; };", "long more = 5;\n\treturn [more, base](int x) { return base + x + (int)more; };")
	if !strings.Contains(said, "not patched") || !strings.Contains(said, "lambda") {
		t.Errorf("a lambda with other captures: %s", said)
	}
	a.want(a.next(), "callback", "612")
}

// A thread that blocks every signal can't be paused with one. hotcraft only
// uses signals where it can't use ptrace.
func TestDeafThread(t *testing.T) {
	t.Setenv("DEAF", "1")
	a := start(t)
	said := a.edit("main.cpp", `"v1"`, `"v2"`)
	if a.signals() {
		if !strings.Contains(said, "blocks signals") {
			t.Errorf("not refused: %s", said)
		}
		a.want(a.next(), "label", "v1")
		if said = a.edit("main.cpp", `"v2"`, `"v3"`); !strings.Contains(said, "blocks signals") {
			t.Errorf("the second time: %s", said)
		}
		a.want(a.next(), "label", "v1")
		return
	}
	a.patched(said, "label()")
	a.want(a.next(), "label", "v2")
}

// A variable that was taken out of the source is still in the program, and
// comes back with the memory it had.
func TestComesBack(t *testing.T) {
	t.Parallel()
	a := start(t)
	const was, now = "static int counter = 90;", "static char counter[100000];"
	a.patched(a.edit("util.c", was, "", "\tcounter++;\n", ""), "c_next")
	said := a.edit("util.c", "int c_next(void) {", now+"\nint c_next(void) {", "n++;", "n++;\n\tcounter[99999]++;")
	if !strings.Contains(said, "the type of counter changed") {
		t.Errorf("not refused: %s", said)
	}
	a.patched(a.edit("util.c", now, was, "\tcounter[99999]++;", "\tn += 100 * (counter > 90);"), "c_next")
	a.poll("counter to have its old value", func() bool {
		n, _, _ := strings.Cut(a.next()["c"], "/")
		return len(n) > 4
	})
}

// gcc calls a nested function through a pointer to code that it writes to the
// stack. Programs without such a function can't run code there.
func TestNestedFunction(t *testing.T) {
	t.Parallel()
	if strings.Contains(env("CC", "cc"), "clang") || runtime.GOOS == "darwin" {
		t.Skip("only gcc has nested functions")
	}
	a := start(t)
	said := a.edit("util.c", "int c_next(void) {\n\tstatic int n = 0;\n\tn++;", "int call(void (*f)(void)) { f(); return 0; }\nint c_next(void) {\n\tstatic int n = 0;\n\tint by = 1;\n\tvoid add(void) { n += by; }\n\tcall(add);")
	if !strings.Contains(said, "nested function") {
		t.Errorf("not refused: %s", said)
	}
	a.next()
}
