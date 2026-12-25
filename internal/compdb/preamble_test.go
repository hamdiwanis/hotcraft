package compdb

import (
	"strings"
	"testing"
)

func TestPreamble(t *testing.T) {
	// The preamble ends at the mark.
	for name, src := range map[string]string{
		"plain":                    "#include <a>\n#include \"b.h\"\n|\nint x;\n",
		"comments":                 "// one\n/* two\n * three */\n\n#include <a>\n|/* four */\nint x;\n",
		"macros before an include": "#define A 1\n#include <a>\n|#define B 2\nint x;\n",
		"long macro":               "#define A(x) \\\n  do { x; } \\\n  while (0)\n#include <a>\n|int x;\n",
		"conditions":               "#if X\n# include <a>\n#else\n#include <b>\n#endif\n|int x;\n",
		"open condition":           "#include <a>\n|#if X\n#include <b>\nint x;\n#endif\n",
		"include after code":       "#include <a>\n|int x;\n#include <b>\n",
		"no include":               "|#define A 1\nint x;\n",
		"code first":               "|int x;\n#include <a>\n",
		"code after a comment":     "#include <a>\n|/* c */ int x;\n#include <b>\n",
		"code after a long one":    "#include <a>\n|/* c\n */ int x;\n#include <b>\n",
		"comment goes on":          "#include <a>\n|#include <b> /* c\n */ int x;\n",
		"line comment goes on":     "#include <a>\n|// c \\\nint x;\n#include <b>\n",
		"windows":                  "#include <a>\r\n\r\n#include <b>\r\n|int x;\r\n",
		"no last newline":          "#include <a>\n|#include <b>",
		"one-line comment":         "/* c */\n#include <a>\n|int x;\n",
	} {
		want, rest, _ := strings.Cut(src, "|")
		if got := Preamble(want + rest); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestRest(t *testing.T) {
	e := Entry{Dir: "/p/build", Source: `/p/a "b".cpp`, Args: []string{"ccache", "g++", "-O0", "-gsplit-dwarf", "-c", `../a "b".cpp`, "-o", "x.o"}}
	src := "#include <a>\n#include <b>\nint x;\n"
	if got, want := e.Rest(src, Preamble(src)), "#line 1 \"/p/a \\\"b\\\".cpp\"\n\n\nint x;\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	got := strings.Join(e.CommandWith("/t/h.hpp", "/t/s.cpp", "/t/o", "/t/d", false), " ")
	if !strings.HasPrefix(got, "ccache g++ -iquote /p -O0 -g ") || !strings.HasSuffix(got, " -include /t/h.hpp -fdebug-prefix-map=/t=/p -MD -MF /t/d -c /t/s.cpp -o /t/o") {
		t.Error(got)
	}
}

func TestIgnorePCH(t *testing.T) {
	made := Entry{Dir: "/p", Source: "/p/a.cpp", Args: strings.Fields("clang++ -Winvalid-pch -Xclang -include-pch -Xclang /p/h.pch -Xclang -include -Xclang /p/h.hxx -c a.cpp")}
	alone := Entry{Dir: "/p", Source: "/p/a.cpp", Args: strings.Fields("clang++ -Xclang -include-pch -Xclang /p/h.pch -c a.cpp")}
	made.IgnorePCH(true)
	alone.IgnorePCH(true)
	if got := strings.Join(made.Command("o", "d"), " "); strings.Contains(got, "h.pch") || !strings.Contains(got, "-Xclang -include -Xclang /p/h.hxx") || !strings.Contains(got, " -Wno-invalid-pch ") {
		t.Error(got)
	}
	if got := strings.Join(alone.Command("o", "d"), " "); !strings.Contains(got, "-Xclang -include-pch -Xclang /p/h.pch") {
		t.Error(got)
	}
}
