package compdb

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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
		"unity build":              "|/* c */\n\n#include \"/p/a.cpp\"\n#include \"/p/b.cpp\"\n",
		"packing":                  "#pragma once\n#pragma GCC diagnostic ignored \"-Wx\"\n#include <a>\n|#pragma pack(push, 1)\n#include <b>\n#pragma pack(pop)\n",
		"hiding":                   "#include <a>\n|# pragma GCC visibility push(hidden)\n#include <b>\n",
		"headers of a unity build": "#include <a.h>\n|#include \"b.c\"\n#include <c.h>\n",
	} {
		want, rest, _ := strings.Cut(src, "|")
		if got := Preamble(want + rest); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestOpen(t *testing.T) {
	for text, want := range map[string]string{
		"int x;\n": "",
		"#pragma once\n#pragma GCC diagnostic push\n#pragma GCC poison x\n": "",
		"#pragma pack(push, 1)\nint x;\n # pragma pack (pop)\n":             "",
		"#pragma pack(push, 1)\n#pragma pack(push, 2)\n#pragma pack(pop)\n": "#pragma pack(push, 1)",
		"#pragma pack(push)\n#pragma pack(1)\n#pragma pack(pop)\n":          "",
		"#pragma pack(4)\n":                                                                "#pragma pack(4)",
		"#pragma pack(4)\n#pragma pack()\n":                                                "",
		"#pragma pack(push, 1)\n#pragma pack()\n":                                          "#pragma pack(push, 1)",
		"#pragma GCC visibility push(default)\n#pragma GCC visibility pop\n":               "",
		"#pragma GCC visibility push(hidden)\n":                                            "#pragma GCC visibility push(hidden)",
		"#pragma GCC push_options\n#pragma GCC target(\"avx\")\n#pragma GCC pop_options\n": "",
		"#pragma GCC target(\"avx\")\n":                                                    "#pragma GCC target(\"avx\")",
		"#pragma push_macro(\"A\")\n#pragma push_macro(\"B\")\n#pragma pop_macro(\"A\")\n": "#pragma push_macro(\"B\")",
		"#pragma scalar_storage_order big-endian\n#pragma scalar_storage_order default\n":  "",
		"#pragma redefine_extname a b\n":                                                   "#pragma redefine_extname a b",
	} {
		if got := Open([]byte(text)); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

func TestSameTokens(t *testing.T) {
	const text = "# 1 \"a.c\"\nint x = 1;\n#pragma pack(1)\n"
	for other, want := range map[string]bool{
		text: true, "# 1 \"/t/b.c\"\n\n\n  int\tx = 1;\n# 7 \"a.c\" 2\n#pragma pack(1)": true, "": false,
		"int x = 2;\n#pragma pack(1)\n": false, "int x = 1;\n": false, text + "int y;\n": false,
	} {
		if SameTokens([]byte(text), []byte(other)) != want || SameTokens([]byte(other), []byte(text)) != want {
			t.Errorf("%q: not %v", other, want)
		}
	}
}

func TestRest(t *testing.T) {
	e := Entry{Dir: "/p/build", Source: `/p/a "b".cpp`, Args: []string{"ccache", "g++", "-O0", "-gsplit-dwarf", "-c", `../a "b".cpp`, "-o", "x.o"}}
	src := "#include <a>\n#include <b>\nint x;\n"
	if got, want := e.Rest(src, Preamble(src)), "#line 1 \"../a \\\"b\\\".cpp\"\n\n\nint x;\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	got := strings.Join(e.CommandWith("/t/h.hpp", "/t/s.cpp", "/t/o", "/t/d", false), " ")
	if !strings.HasPrefix(got, "ccache g++ -iquote .. -O0 -g ") || !strings.HasSuffix(got, " -include /t/h.hpp -fdebug-prefix-map=/t=/p -MD -MF /t/d -c /t/s.cpp -o /t/o") {
		t.Error(got)
	}
}

// Files that a compiler sees in another way still have the names that they
// would have in the build.
func TestFileNames(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cxx := cmp.Or(os.Getenv("CXX"), "c++")
	says, _ := exec.Command(cxx, "--version").CombinedOutput()
	clang := strings.Contains(string(says), "clang")
	const src = "#include \"near.h\"\n#include <far.h>\n\nconst char *own() { return \"@\" __FILE__; }\nconst char *all(int n) { return n ? near() : far(); }\n"
	for path, text := range map[string]string{
		"src/a.cpp": src, "src/near.h": "inline const char *near() { return \"@\" __FILE__; }\n", "inc/far.h": "inline const char *far() { return \"@\" __FILE__; }\n",
	} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(path)), 0o755)
		os.WriteFile(filepath.Join(dir, path), []byte(text), 0o644)
	}
	os.Mkdir(filepath.Join(dir, "build"), 0o755)
	os.Mkdir(filepath.Join(dir, "tmp"), 0o755)
	names := regexp.MustCompile(`@[\w./-]+\x00`)
	for _, c := range [][]string{{"src", "a.cpp"}, {"build", "../src/a.cpp"}, {".", "src/a.cpp"}, {"src", dir + "/src/a.cpp"},
		{"src", "a.cpp", "-fmacro-prefix-map=../inc=own"}, {"src", "a.cpp", "-ffile-prefix-map=./="}, {"build", dir + "/src/a.cpp", "-ffile-prefix-map=" + dir + "/=/"}} {
		in := filepath.Join(dir, c[0])
		inc, _ := filepath.Rel(in, filepath.Join(dir, "inc"))
		e := Entry{Dir: in, Source: filepath.Join(dir, "src/a.cpp"), Args: append([]string{cxx, "-I" + inc, "-c", c[1]}, c[2:]...)}
		run := func(args []string) {
			t.Helper()
			cmd := exec.Command(args[0], args[1:]...)
			cmd.Dir = in
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, b)
			}
		}
		strs := func(o string) []string {
			b, _ := os.ReadFile(o)
			var out []string
			for _, m := range names.FindAll(b, -1) {
				out = append(out, string(m[:len(m)-1]))
			}
			slices.Sort(out)
			return slices.Compact(out)
		}
		at := func(n string) string { return filepath.Join(dir, "tmp", n) }
		run(append([]string{cxx, "-I" + inc, "-c", c[1], "-o", at("build.o")}, c[2:]...))
		run(e.Command(at("normal.o"), at("d")))
		pre := Preamble(src)
		os.WriteFile(at("h.hpp"), []byte(e.Header(pre)), 0o644)
		args, _ := e.Precompile(at("h.hpp"), at("d"), clang)
		run(args)
		os.WriteFile(at("rest.cpp"), []byte(e.Rest(src, pre)), 0o644)
		run(e.CommandWith(at("h.hpp"), at("rest.cpp"), at("fast.o"), at("d"), clang))
		want := strs(at("build.o"))
		if len(want) != 3 {
			t.Fatalf("the build has %q", want)
		}
		for _, o := range []string{"normal.o", "fast.o"} {
			if got := strs(at(o)); !slices.Equal(got, want) {
				t.Errorf("%q: %s has %q, want %q", c, o, got, want)
			}
		}
	}
}
