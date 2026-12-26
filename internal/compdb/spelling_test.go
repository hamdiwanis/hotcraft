package compdb

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLanguage(t *testing.T) {
	for args, want := range map[string]string{
		"cc -c a.c":                               "c",
		"cc -xc++ -c a.c":                         "c++",
		"cc -x c++ -c a.c":                        "c++",
		"cc --language=c++ -c a.c":                "c++",
		"cc --language c++ -c a.c":                "c++",
		"cc -xc++ -xnone -c a.c":                  "c",
		"cc -x c++ -x c -c a.c":                   "c",
		"cc -c a.c -x c++":                        "c",
		"cc -xc++ -c a.c -xnone":                  "c++",
		"cc -Xclang -x -Xclang c++ -c a.c":        "c",
		"icx -xAVX -c a.c":                        "c",
		"g++ -c a.c":                              "c++",
		"env -u A CXX=g++ ccache gcc -c a.c":      "c",
		"ccache /usr/bin/x86-linux-g++-13 -c a.c": "c++",
		"clang++ -x c -c a.c":                     "c",
	} {
		e := entry("/p", "/p/a.c", args)
		e.Respond()
		if got := e.language(); got != want {
			t.Errorf("%s: %s, want %s", args, got, want)
		}
		if got := slices.Contains(e.AllTypes(e.Command("o", "d"), false, false), "-femit-class-debug-always"); got != (want == "c++") {
			t.Errorf("%s: all types: %v", args, got)
		}
		m := strings.Join(e.Macros(true, "empty.c"), " ")
		if end := map[bool]string{true: " -dM -E empty.c", false: " -dM -E -x " + want + " /dev/null"}[e.asked() == ""]; !strings.HasSuffix(m, end) {
			t.Errorf("%s: macros with %s", args, m)
		}
		if got := e.Precompilable(); got != (e.asked() == "" && !strings.Contains(args, "-Xclang")) {
			t.Errorf("%s: precompilable: %v", args, got)
		}
		c := e.Command("o", "d")
		if behind := strings.HasSuffix(args, " c++") && strings.Contains(args, "a.c -x"); behind && slices.Contains(c, "-x") {
			t.Errorf("%s became %q", args, c)
		}
	}
}

func TestPlainly(t *testing.T) {
	for args, want := range map[string]string{
		"-includea.h -include b.h -imacrosc.h -include-pch d.pch":         "-include a.h -include b.h -imacros c.h -include-pch d.pch",
		"--include=a.h --include-directory=d --include-directory d":       "-include a.h -Id -I d",
		"--define-macro=A=1 --optimize=2 --optimize --debug --output=x.o": "-DA=1 -O2 -O -g -ox.o",
		"-Wp,-DA,-include,a.h":                    "-Xpreprocessor -DA -Xpreprocessor -include -Xpreprocessor a.h",
		"-Xlinker -xc -Xclang -includea.h -xHost": "-Xlinker -xc -Xclang -includea.h -xHost",
		"--std=c++20 --coverage --sysroot=/x":     "--std=c++20 --coverage --sysroot=/x",
	} {
		if got := strings.Join(Plainly(strings.Fields(args)), " "); got != want {
			t.Errorf("%s: %s, want %s", args, got, want)
		}
	}
	e := entry("/p", "/p/a.c", "cc -O2 -Xlinker -O0 -Wa,-O0 -Xassembler -O0 -c a.c")
	if e.Optimised() != "-O2" {
		t.Error("an option of the linker or the assembler changed the optimisation")
	}
	e = entry("/p", "/p/a.c", "cc -Wp,-include,a.h,-I,d,-Ie -Xclang -include -Xclang b.h -DX -c a.c")
	e.Respond()
	folders, names := e.Search()
	if !slices.Equal(folders[:2], []string{"/p/d", "/p/e"}) || !slices.Equal(names, []string{`"a.h`, `"b.h`}) {
		t.Errorf("%q %q", folders, names)
	}
	if got := strings.Join(e.Macros(false, "empty.c"), " "); got != "cc -DX -dM -E empty.c" {
		t.Error(got)
	}
}

// gcc up to 14 and clang take a backslash in quotes for an escape. All look for a file
// that another one names from the folder of the command.
func TestResponseText(t *testing.T) {
	dir := folder(t, map[string]string{
		"sub/a.rsp": `'-DA="[\\n]"' "-DB=\"\\t\"" -DC=\"a\\tb\" "" 'open @sub/b.rsp` + "\n",
		"sub/b.rsp": "",
		"sub/c.rsp": "@sub/d.rsp @d.rsp",
		"sub/d.rsp": "-DD",
	})
	e := entry(dir, dir+"/a.c", "true @sub/a.rsp @sub/c.rsp -c a.c")
	e.Respond()
	want := []string{"true", `-DA="[\n]"`, `-DB="\t"`, `-DC="a\tb"`, "", "open @sub/b.rsp\n", "-DD", "@d.rsp", "-c", "a.c"}
	if !slices.Equal(e.Args, want) {
		t.Errorf("%q, want %q", e.Args, want)
	}
}

// The compiler here gives the macros the same values with hcc's reading.
func TestResponseOfCompiler(t *testing.T) {
	dir := folder(t, map[string]string{
		"a.rsp": `'-DA=\\a\b' "-DB=\\a\b\$" "-DC=\"\\t\"" -DD=\\a\b\$ '-DE=x\\' "-DF=\'\"" -DG=x"y"z ` + "\"-DH=\\`\" \"-DI=x\\\ny\" -DJ=x\\\ny\r\n",
	})
	cc := cmp.Or(os.Getenv("CC"), "cc")
	macros := func(args []string) string {
		cmd := exec.Command(args[0], append(slices.Clone(args[1:]), "-dM", "-E", "-x", "c", os.DevNull)...)
		cmd.Dir = dir
		b, err := cmd.Output()
		if err != nil || !strings.Contains(string(b), "#define A ") {
			t.Fatal(err, string(b))
		}
		return string(b)
	}
	e := Entry{Dir: dir, Source: filepath.Join(dir, "a.c"), Args: []string{cc, "@a.rsp"}}
	want := macros(e.Args)
	if e.Respond(); slices.Contains(e.Args, "@a.rsp") {
		t.Fatalf("%q", e.Args)
	}
	if got := macros(e.Args); got != want {
		t.Errorf("%q has other macros than the compiler makes of the file", e.Args)
	}
}

func TestSplit(t *testing.T) {
	got, err := Split(`a\ b '\\c' "\\d\e\$" x\` + "\ny \"\" ")
	if want := []string{"a b", `\\c`, `\d\e$`, "xy", ""}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	if _, err := Split("a 'b"); err == nil {
		t.Error("an unclosed quote")
	}
}
