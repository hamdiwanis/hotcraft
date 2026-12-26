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
