package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A save can't go in if it was compiled with a header that the program has an
// older version of in another file.
func TestOlderHeader(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "versions")
	const held = "not patched: api.h changed, and prog.cpp, which uses it, doesn't compile"
	const fresh = "#include \"api.h\"\nint fresh() { return speed + 200; }\n"
	is := func(user, other string) {
		t.Helper()
		a.want(a.next(), "user", user, "other", other, "scaled", "6")
	}
	is("103", "1")

	contains(t, a.edit("api.h", "int speed", "double speed"), "compile error", "prog.cpp:3:")
	contains(t, a.edit("user.cpp", "+ 100", "+ 110"), held)
	is("103", "1")
	a.patched(a.edit("other.cpp", "return 1", "return 2"), "other()")
	is("103", "2")
	contains(t, a.edit("other.cpp", "int other() { return 2; }", "#include \"api.h\"\nint other() { return speed; }"), held)
	is("103", "2")
	a.patched(a.edit("api.h", "double speed", "int speed"), "user()", "other()")
	is("113", "3")

	// The header is as it was, but one of its files isn't.
	contains(t, a.edit("prog.cpp", "return 6;", "return 7"), "compile error")
	a.patched(a.edit("user.cpp", "+ 110", "+ 120"), "user()")
	contains(t, a.edit("api.h", "#pragma once", "#pragma once\n// a note"), "compile error")
	contains(t, a.edit("user.cpp", "+ 120", "+ 130"), held)
	is("123", "3")
	a.patched(a.edit("api.h", "\n// a note", ""), "user()")
	is("133", "3")

	contains(t, a.edit("api.h", "int speed", "double speed"), "compile error")
	contains(t, a.edit("other.cpp", "#include \"api.h\"\nint other() { return speed; }", "int fresh();\nint other() { return fresh(); }"), "fresh()")
	contains(t, a.hears(func() { a.write("fresh.cpp", fresh) }), held)
	is("133", "3")
	contains(t, a.edit("prog.cpp", "return 7", "return 6;", "int speed", "double speed"), "the type of speed changed")
	contains(t, a.edit("other.cpp", "return fresh();", "return fresh() + 1;"), "not patched")
	contains(t, a.edit("user.cpp", "+ 130", "+ 140"), "the type of speed changed")
	is("133", "3")
	contains(t, a.edit("prog.cpp", "double speed", "int speed"), "compile error")
	contains(t, a.edit("api.h", "double speed", "int speed"), "✓ patched", "fresh.cpp is new in the program")
	is("143", "204")
}

// A new header comes before the one that the program was built with.
func TestHidingHeader(t *testing.T) {
	t.Parallel()
	for _, before := range []bool{false, true} {
		t.Run(map[bool]string{false: "during a compile", true: "before a save"}[before], func(t *testing.T) {
			t.Parallel()
			testHidingHeader(t, before)
		})
	}
}

func testHidingHeader(t *testing.T, before bool) {
	a := buildFiles(t, map[string]string{
		"inc/speed.h": "extern int speed;\n",
		"prog.h":      "#include <speed.h>\n",
		"prog.cpp":    "#include \"prog.h\"\nint speed = 3;\n",
		"user.cpp":    "#include <speed.h>\nint user() { return speed + 100; }\n",
		"main.cpp": `#include <cstdio>
#include <unistd.h>
int user();
int main() {
	for (int tick = 1;; tick++) {
		printf("tick=%d user=%d\n", tick, user());
		fflush(stdout);
		usleep(5000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0", "-Iover", "-Iinc"} })
	a.wrap(`[ ! -e next ] || { mkdir -p over; mv next over/speed.h; }`)
	mode := "off" // the faster compile has read the headers already
	if before {
		mode = os.Getenv("HOTCRAFT_FAST")
	}
	a.start(mode, nil)
	a.want(a.next(), "user", "103")
	contains(t, a.edit("prog.cpp", "int speed = 3;", "int speed = 3; // m/s"), "no function changed")

	const header = "extern double speed;\n"
	if before {
		contains(t, a.hears(func() { a.write("over/speed.h", header) }), "compile error", "prog.cpp")
	} else {
		a.write("next", header)
	}
	contains(t, a.edit("user.cpp", "+ 100", "+ 110"), "not patched: speed.h changed, and prog.cpp, which uses it, doesn't compile")
	a.refused(a.edit("prog.cpp", "int speed", "double speed"), "the type of speed changed")
	a.want(a.next(), "user", "103")
	a.remove("over/speed.h")
	a.patched(a.edit("prog.cpp", "double speed", "int speed"), "user()")
	a.want(a.next(), "user", "113")
}

// A file gets a header that is saved again during the compile, and another one
// that is saved again after it.
func TestNewHeaderAgain(t *testing.T) {
	t.Parallel()
	a := build(t, "versions")
	a.rewrite("other.cpp", "int other() { return 1; }", "int more() { return 1; }\nint other() { return more(); }")
	a.sh("sh", "build.sh")
	a.wrap(`"$@"; code=$?; ! mv next now.$$ 2> /dev/null || { cat now.$$ > whole.$$ && mv whole.$$ late.h; }; exit $code`)
	need(t, "c++filt")
	tool, _ := exec.LookPath("c++filt")
	a.write("bin/c++filt", "#!/bin/sh\n[ ! -e '"+a.dir+"/soon' ] || { cat '"+a.dir+"/soon' > '"+a.dir+"/whole'; mv '"+a.dir+"/whole' '"+a.dir+"/later.h'; rm '"+a.dir+"/soon'; }\nexec "+tool+" \"$@\"\n")
	if err := os.Chmod(filepath.Join(a.dir, "bin/c++filt"), 0o755); err != nil {
		t.Fatal(err)
	}
	a.env = append(a.env, "PATH="+a.dir+"/bin:"+os.Getenv("PATH"))
	a.ready(os.Getenv("HOTCRAFT_FAST"), nil)

	a.put("late.h", "enum { LATE = 5 };\n")
	a.put("next", "enum { LATE = 2 };\n")
	a.patched(a.edit("other.cpp", "int more()", "#include \"late.h\"\nint more()", "return more();", "return more() + LATE;"), "other()")
	a.want(a.next(), "other", "3")

	a.put("later.h", "enum { LATER = 10 };\n")
	a.put("soon", "enum { LATER = 20 };\n")
	a.patched(a.edit("other.cpp", "\"late.h\"", "\"late.h\"\n#include \"later.h\"", "return 1;", "return LATER;"), "more()")
	a.see("other", "22")
}

func TestNewHeaderEmpty(t *testing.T) {
	t.Parallel()
	a := build(t, "versions")
	a.wrap(`! mv next now 2> /dev/null || { : > late.h; (sleep 0.5; cat now > late.h) > /dev/null 2>&1 & }`)
	a.ready(os.Getenv("HOTCRAFT_FAST"), nil)
	a.put("late.h", "enum { LATE = 5 };\n")
	a.put("next", "enum { LATE = 2 };\n")
	a.edit("other.cpp", "int other() { return 1; }", "#include \"late.h\"\nint other() { return LATE; }")
	a.see("other", "2")
}
