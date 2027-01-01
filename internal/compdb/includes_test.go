package compdb

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestScan(t *testing.T) {
	dir := folder(t, map[string]string{
		"src/a.c":        "#include \"a.h\"\n  #  include <lib.h> // the first of two\n/* one */ #include \"../up.h\"\nint x; // see #include \"no.h\"\n#ifdef NEVER\n#include \"never.h\"\n#endif\n#include NAME\n#include <stdio.h>",
		"src/b.c":        "#include \"a.h\"\n#include <vendor.h>\n",
		"src/a.h":        "#pragma once\n#include \"deep/d.h\"\n",
		"src/deep/d.h":   "#include \"../a.h\"\n#include \"e.h\"\n#include \"DIR/abs.h\"\n",
		"src/deep/e.h":   "",
		"src/no.h":       "",
		"src/never.h":    "",
		"first/lib.h":    "#include_next <lib.h>\n",
		"second/lib.h":   "#include <first.h>\n",
		"second/first.h": "",
		"up.h":           "", "abs.h": "", "pre.h": "#include \"early.h\"\n", "early.h": "",
		"vendor/vendor.h": "",
	})
	d := filepath.Join(dir, "src/deep/d.h")
	b, _ := os.ReadFile(d)
	os.WriteFile(d, []byte(strings.ReplaceAll(string(b), "DIR", dir)), 0o644)
	read := map[string]int{}
	s := &Scan{Read: func(path string) []byte {
		read[path]++
		b, _ := os.ReadFile(path)
		return b
	}}
	names := func(files []string) []string {
		var out []string
		for _, f := range files {
			rel, _ := filepath.Rel(dir, f)
			out = append(out, rel)
		}
		slices.Sort(out)
		return out
	}
	headers := func(e *Entry) []string {
		files, _ := s.Headers(e)
		return files
	}
	e := &Entry{Dir: dir, Source: filepath.Join(dir, "src/a.c"), Args: strings.Fields("cc -Ifirst -I second -Xclang -include -Xclang pre.h -c src/a.c")}
	want := []string{"abs.h", "early.h", "first/lib.h", "pre.h", "second/first.h", "second/lib.h", "src/a.h", "src/deep/d.h", "src/deep/e.h", "src/never.h", "up.h"}
	if got := names(headers(e)); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	e = &Entry{Dir: "/elsewhere", Source: filepath.Join(dir, "src/b.c"), Args: []string{"cc", "-isystem", filepath.Join(dir, "vendor"), "-c", filepath.Join(dir, "src/b.c")}}
	if got := names(headers(e)); !slices.Equal(got, []string{"abs.h", "src/a.h", "src/deep/d.h", "src/deep/e.h"}) {
		t.Errorf("another folder: %q", got)
	}
	for f, n := range read {
		if n > 1 {
			t.Errorf("read %s %d times", f, n)
		}
	}
}

// A new file in one of these places would be taken.
func TestScanAbsent(t *testing.T) {
	dir := folder(t, map[string]string{
		"src/a.c": "#include \"both.h\"\n#include <both.h>\n#if defined(__has_include) && \\\n  __has_include( \"some.h\" ) || __has_include(<deep/other.h>)\n#elif __has_include_next(<both.h>)\n#endif\n# if __has_include(NAME)\n#endif\n#include <stdio.h>\n",
		"one/x":   "", "two/both.h": "#include \"next.h\"\n",
	})
	s := &Scan{Read: func(path string) []byte {
		b, _ := os.ReadFile(path)
		return b
	}}
	files, absent := s.Headers(&Entry{Dir: dir, Source: filepath.Join(dir, "src/a.c"), Args: strings.Fields("cc -Ione -Itwo -c src/a.c")})
	var got []string
	for _, f := range append(files, absent...) {
		rel, _ := filepath.Rel(dir, f)
		got = append(got, rel)
	}
	want := []string{"two/both.h", "src/both.h", "one/both.h", "src/some.h", "one/some.h", "two/some.h", "one/deep/other.h", "two/deep/other.h", "one/stdio.h", "two/stdio.h", "two/next.h", "one/next.h"}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestUnder(t *testing.T) {
	e := &Entry{Dir: "/p/build", Source: "/p/src/a.c", Args: []string{"/p/cc", "-I/p/src/", "-I../inc", "-isystem", "/usr/x", "-Xclang", "-include", "-Xclang", "/p/build/pch.h", "-DFILE=\"/p/src/x\"", "-ffile-prefix-map=/p/=", "-c", "/p/src/a.c"}, PCH: "/p/build/all.h"}
	in := func(path string) bool { return path == "/p" || path == "/p/src" || path == "/p/build" }
	got := e.Under("/m", in)
	want := []string{"/p/cc", "-I/m/p/src", "-I../inc", "-isystem", "/usr/x", "-Xclang", "-include", "-Xclang", "/m/p/build/pch.h", "-DFILE=\"/p/src/x\"", "-ffile-prefix-map=/p/=", "-c", "/m/p/src/a.c", "-ffile-prefix-map=/m=", "-ffile-prefix-map=/m/p/="}
	if got.Dir != "/m/p/build" || got.Source != "/m/p/src/a.c" || got.PCH != "/m/p/build/all.h" || !slices.Equal(got.Args, want) {
		t.Errorf("%s %s %s %q", got.Dir, got.Source, got.PCH, got.Args)
	}
	if built := e.AsBuilt(); got.Exact || e.Exact || !built.Under("/m", in).Exact {
		t.Error("only a copy of an entry as built is compiled as built")
	}
	if e.Args[1] != "-I/p/src/" {
		t.Error("the entry itself was changed")
	}
	text := "#include \"/p/src/a.h\"\n#if __has_include(\"/p/x.h\") && __has_include(</p/y.h>)\n#endif\n#include \"b.h\"\n#include </q/c.h>\nchar *s = \"/p/src\";\n"
	if got := string(Redirect([]byte(text), func(p string) string { return "/m" + p })); got != "#include \"/m/p/src/a.h\"\n#if __has_include(\"/m/p/x.h\") && __has_include(</m/p/y.h>)\n#endif\n#include \"b.h\"\n#include </m/q/c.h>\nchar *s = \"/p/src\";\n" {
		t.Errorf("%s", got)
	}
}

func TestOddIncludes(t *testing.T) {
	for text, want := range map[string]string{
		"%:include \"a.h\"\n":                          `"a.h`,
		"int x;\n %: include <a.h>\n":                  `<a.h`,
		"??=include \"a.h\"\n":                         `"a.h`,
		"#/**/include \"a.h\"\n":                       `"a.h`,
		"# /* one */ /* two\n */ include/**/\"a.h\"\n": `"a.h`,
		"#\\\ninclude \\\r\n <a.h>\n":                  `<a.h`,
		"\f#\vinclude \"a.h\"\n":                       `"a.h`,
		"#if __has_include /**/ ( \"a.h\" )\n":         `"a.h`,
		"#define __has_include(x) 0\n":                 "",
		"#incl\\\nude \"a.h\"\n":                       "not whole",
		"#include /* one\n */ \"a.h\"\n":               "not whole",
		"#include /* no end":                           "not whole",
		"#define S(x) #x\\\n#x\n":                      "",
		"int a = b %:include;\n":                       "",
	} {
		names, whole := Named([]byte(text))
		got := strings.Join(names, " ")
		if !whole {
			got = "not whole"
		}
		if got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}
