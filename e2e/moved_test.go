package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const callsBump = "extern \"C\" long bump(long n);\nint extra() { return (int)bump(41); }"

// both saves files at once: hotcraft stands still until all are there.
func (a *app) both(files map[string]string) string {
	a.t.Helper()
	return a.hears(func() {
		for name, text := range files {
			if err := os.WriteFile(filepath.Join(a.dir, name+".new"), []byte(text), 0o644); err != nil {
				a.t.Fatal(err)
			}
		}
		if a.cmd != nil {
			a.cmd.Process.Signal(syscall.SIGSTOP)
			defer a.cmd.Process.Signal(syscall.SIGCONT)
		}
		for name := range files {
			if err := os.Rename(filepath.Join(a.dir, name+".new"), filepath.Join(a.dir, name)); err != nil {
				a.t.Fatal(err)
			}
		}
	})
}

func (a *app) read(name string, pairs ...string) string {
	a.t.Helper()
	b, err := os.ReadFile(filepath.Join(a.dir, name))
	if err != nil {
		a.t.Fatal(err)
	}
	for i := 0; i < len(pairs); i += 2 {
		if strings.Count(string(b), pairs[i]) != 1 {
			a.t.Fatalf("%q isn't in %s once", pairs[i], name)
		}
	}
	return strings.NewReplacer(pairs...).Replace(string(b))
}

// A static function that another file calls now, in each order of the saves.
func TestNotStaticFunction(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"caller first", "function first", "together"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			a := startProgram(t, "files")
			main, util := a.read("main.cpp", oldExtra, callsBump), a.read("util.c", "static long bump", "long bump")
			switch order {
			case "caller first":
				contains(t, a.both(map[string]string{"main.cpp": main}), "not patched", "the program has no bump")
				a.want(a.next(), "extra", "0")
				a.patched(a.both(map[string]string{"util.c": util}), "extra()", "*")
			case "function first":
				a.both(map[string]string{"util.c": util})
				a.patched(a.both(map[string]string{"main.cpp": main}), "extra()", "*")
			default:
				a.patched(a.both(map[string]string{"main.cpp": main, "util.c": util}), "extra()", "*")
			}
			a.want(a.next(), "extra", "42")
			a.patched(a.edit("util.c", "return n + 1;", "return n + 1 + (n == 41 ? calls * 1000 : 0);"), "bump")
			if st := a.next(); st.num("extra")/1000 < st.num("tick") {
				t.Errorf("calls began again: %v", st)
			}
		})
	}
}

const (
	step     = "int step(int x) {\n\tstatic int calls = 0;\n\tcalls++;\n\ttls_calls++;\n\ttotal += x;\n\treturn calls;\n}\n"
	stepElse = "int step(int x) {\n\tstatic int calls = 0;\n\tcalls++;\n\ttls_calls++;\n\ttotal += x;\n\treturn calls + 1000000;\n}\n"
)

func (a *app) stepped() {
	a.t.Helper()
	st := a.next()
	if st.num("calls") != 1000000+st.num("tick") || st.num("total") != 1000+st.num("tick") || st.num("tls") != st.num("tick") {
		a.t.Errorf("not the new code, or a variable lost its value: %v", st)
	}
}

// A function goes to another file of the program and changes in the same save.
func TestMovedAndChanged(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	said := a.both(map[string]string{"main.cpp": a.read("main.cpp", step, ""), "other.cpp": a.read("other.cpp") + stepElse})
	a.patched(said, "step(int)", "*")
	contains(t, said, "other.cpp has functions or variables that were in main.cpp")
	a.stepped()
	a.patched(a.edit("other.cpp", "calls + 1000000", "calls + 2000000"), "step(int)")
}

// A function moves unchanged, and its new file has a variable of the same name.
func TestMovedToOtherVariable(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	const bump = "int other_bump() {\n\tcounter += 1;\n\treturn counter;\n}\n"
	a.patched(a.both(map[string]string{"other.cpp": a.read("other.cpp", bump, ""), "main.cpp": a.read("main.cpp") + bump}), "other_bump()", "*")
	if st := a.next(); max(st.num("other")-st.num("counter"), st.num("counter")-st.num("other")) > 1 {
		t.Errorf("it still counts with the variable of other.cpp: %v", st)
	}
	a.patched(a.edit("main.cpp", "counter += 1;\n\treturn counter;", "return counter + 1000000;"), "other_bump()")
	if st := a.next(); st.num("other")-1000000 > st.num("counter") || st.num("other") < 1000000 {
		t.Errorf("%v", st)
	}
}

// A changed copy in another file does nothing until the first one is gone.
func TestCopiedThenCut(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	contains(t, a.both(map[string]string{"other.cpp": a.read("other.cpp") + stepElse}), futile, "step(int) is in main.cpp and in other.cpp, and only one of them can be part of the program")
	st := a.next()
	a.want(st, "calls", st["tick"])
	a.patched(a.both(map[string]string{"main.cpp": a.read("main.cpp", step, "")}), "step(int)", "*")
	a.stepped()
}

// The program's objects of a type are still there when no file has it anymore.
func TestTypeThatCameBack(t *testing.T) {
	t.Parallel()
	const shape, wider = "struct Shape {\n\tint side;\n};\n", "struct Shape {\n\tint more, side;\n};\n"
	const own = "static Shape own;\nint extra() { return own.side + 1; }"
	for _, back := range []struct {
		name, header, main string
		refused            bool
	}{
		{"in the header", wider, own, true},
		{"in another file", "", wider + own, true},
		{"as it was", "", shape + own, false},
	} {
		t.Run(back.name, func(t *testing.T) {
			t.Parallel()
			a := startProgram(t, "files")
			a.patched(a.both(map[string]string{
				"app.h":     a.read("app.h", shape, ""),
				"other.cpp": a.read("other.cpp", "static Shape shape = {7};\n", "", "scale(shape.side)", "scale(8)"),
			}), "other_scaled()", "*")
			a.want(a.next(), "scaled", "8")
			if back.header != "" { // nothing uses it yet
				contains(t, a.both(map[string]string{"app.h": a.read("app.h", "#pragma once\n", "#pragma once\n"+back.header)}), "no function changed")
			}
			said := a.both(map[string]string{"main.cpp": a.read("main.cpp", oldExtra, back.main)})
			if back.refused {
				contains(t, said, "not patched", "the layout of Shape changed")
				a.want(a.next(), "extra", "0")
				return
			}
			a.patched(said, "extra()", "*")
			a.want(a.next(), "extra", "1")
		})
	}
}

// The closures of a function that goes to a new file.
func TestMovedClosures(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"together", "the old file first"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			c := startClosures(t)
			const head, decl = "#include \"fn.h\"\nextern int calls;\n", "Fn *more(Fn *to, int a);\n"
			start := c.app.read("main.cpp")
			i := strings.Index(start, "Fn *more(")
			more := start[i : i+strings.Index(start[i:], "}\n\n")+2]
			save := func(when, main, new string) {
				t.Helper()
				c.version++
				main = strings.Replace(main, "version() { return 0; }", fmt.Sprintf("version() { return %d; }", c.version), 1)
				contains(t, c.both(map[string]string{"main.cpp": main, "new.cpp": new}), "✓ patched")
				c.live()
				c.check(when)
			}
			pid, there := c.next()["pid"], strings.Replace(start, more, decl, 1)
			if order != "together" {
				c.both(map[string]string{"main.cpp": there})
			}
			save("moved", there, head+more)
			front := strings.Replace(more, "\t*to++", "\t*to++ = [a](int x) { return x * 5 - a + 7013; };\n\t*to++", 1)
			save("one in front", there, head+front)
			save("a change", there, head+strings.Replace(front, "x - a + 7011", "x - a * 3 + 7111", 1))
			back := strings.Replace(start, more, strings.Replace(front, "x - a + 7011", "x - a * 3 + 7111", 1), 1)
			save("back", back, head)
			save("a change where it was first", strings.Replace(back, "x - a * 3 + 7111", "x - a * 4 + 7211", 1), head)
			c.want(c.next(), "pid", pid)
		})
	}
}

// A file begins to use a variable that is only in the program anymore. The one that comes in
// its place is in a file that hcc refused.
func TestUsesDeletedVariable(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"count.cpp": "struct R { int a; };\nstatic R r = {1};\nstatic long uses = 1000;\nlong use() { return ++uses + r.a - 1; }\n",
		"other.cpp": "long uses = 77000;\nlong other() { return ++uses; }\n",
		"third.cpp": "long third() { return 3; }\n",
		"main.cpp":  "#include <cstdio>\n#include <unistd.h>\nlong use();\nlong other();\nlong third();\nint main() {\n\tfor (int tick = 1;; tick++) {\n\t\tprintf(\"tick=%d uses=%ld other=%ld third=%ld pid=%d\\n\", tick, use(), other(), third(), (int)getpid());\n\t\tfflush(stdout);\n\t\tusleep(5000);\n\t}\n}\n",
	}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.next()
	a.both(map[string]string{"other.cpp": "long other() { return 1; }\n"})
	a.refused(a.edit("count.cpp", "int a", "long a", "static long uses", "long uses"))
	a.refused(a.edit("third.cpp", "long third() { return 3; }", "extern long uses;\nlong third() { return uses; }"), "third.cpp uses the variable uses, and no file of the program has that anymore")
	a.want(a.next(), "third", "3")
	a.both(map[string]string{"other.cpp": "long uses = 77000;\nlong other() { return ++uses; }\n", "count.cpp": a.read("count.cpp", "long a", "int a", "\nlong uses", "\nstatic long uses")})
	a.edit("third.cpp", "return uses", "return uses + 0")
	if st := a.next(); st.num("third") < 77000 {
		t.Errorf("the variable is back: %v", st)
	}
}

// The new home of a variable can be a new file, or come after the file that uses it.
func TestVariableForNewUser(t *testing.T) {
	t.Parallel()
	gone, user := "long own() { return 1; }\n", "extern long level;\nlong use() { return level; }\n"
	was, level := "long level = 1000;\nlong own() { return ++level; }\n", "long level = 1000;\n"
	for name, saves := range map[string][]map[string]string{
		"new file at once":  {{"own.cpp": gone, "use.cpp": user, "level.cpp": level}},
		"new file first":    {{"own.cpp": gone, "level.cpp": level}, {"use.cpp": user}},
		"new file later":    {{"own.cpp": gone}, {"use.cpp": user, "level.cpp": level}},
		"file after refuse": {{"own.cpp": gone}, {"use.cpp": user}, {"rest.cpp": level + "long rest() { return 3; }\n"}},
		"back after refuse": {{"own.cpp": gone}, {"use.cpp": user}, {"own.cpp": was}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{
				"own.cpp":  was,
				"use.cpp":  "long use() { return 2; }\n",
				"rest.cpp": "long rest() { return 3; }\n",
				"main.cpp": "#include <cstdio>\n#include <unistd.h>\nlong own();\nlong use();\nlong rest();\nint main() {\n\tfor (int tick = 1;; tick++) {\n\t\tprintf(\"tick=%d own=%ld use=%ld rest=%ld\\n\", tick, own(), use(), rest());\n\t\tfflush(stdout);\n\t\tusleep(5000);\n\t}\n}\n",
			}, func(string) []string { return []string{"-g", "-O0"} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.next()
			for i, files := range saves {
				if strings.HasSuffix(name, "refuse") && i == 1 {
					a.refused(a.edit("use.cpp", "long use() { return 2; }\n", user), "use.cpp uses the variable level, and no file of the program has that anymore")
					continue
				}
				a.both(files)
			}
			if st := a.next(); st.num("use") <= 1000 {
				t.Errorf("the new user has no value: %v", st)
			}
		})
	}
}
