package e2e

import "testing"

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
