package coff

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// compile gives the object file of a source for Windows, as clang makes it.
func compile(t *testing.T, file, source string, options ...string) []byte {
	t.Helper()
	if _, err := exec.LookPath("clang"); err != nil {
		t.Skip("needs clang")
	}
	dir := t.TempDir()
	in, out := filepath.Join(dir, file), filepath.Join(dir, "a.obj")
	if err := os.WriteFile(in, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"--target=x86_64-pc-windows-msvc", "-c", "-o", out, in}, options...)
	if b, err := exec.Command("clang", args...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const source = `
extern int other;
static int n = 7;
inline int twice(int i) { return 2 * i; }
int __declspec(selectany) picked = 3;
int f(int i) { return twice(i) + n++ + other + picked; }
`

func TestRead(t *testing.T) {
	o, err := Read(compile(t, "a.cpp", source, "-ffunction-sections", "-fdata-sections"))
	if err != nil {
		t.Fatal(err)
	}
	at := names(o)
	for name, want := range map[string]struct {
		flags uint32
		data  []byte
	}{
		"?f@@YAHH@Z":     {Code, nil},
		"?twice@@YAHH@Z": {Code | Comdat, nil},
		"?picked@@3HA":   {Write | Comdat, []byte{3, 0, 0, 0}},
	} {
		s := at[name]
		if s == nil || s.Class != External || s.Section < 1 {
			t.Errorf("%s: %+v", name, s)
			continue
		}
		p := o.Sections[s.Section-1]
		if p.Flags&want.flags != want.flags || want.data != nil && !bytes.Equal(p.Data, want.data) || want.flags&Comdat != 0 && p.Key != s {
			t.Errorf("%s is in %+v", name, p)
		}
	}
	if s := at["?other@@3HA"]; s == nil || s.Section != 0 {
		t.Errorf("other: %+v", s)
	}
	to := map[string]bool{}
	for _, r := range o.Sections[at["?f@@YAHH@Z"].Section-1].Relocs {
		to[o.Symbols[r.Symbol].Name] = r.Type >= Rel32 && r.Type <= Rel32Plus
	}
	if !to["?other@@3HA"] || !to["?twice@@YAHH@Z"] {
		t.Errorf("f refers to %v", to)
	}
}

func names(o *Object) map[string]*Symbol {
	out := map[string]*Symbol{}
	for _, s := range o.Symbols {
		if s != nil && !s.Whole {
			out[s.Name] = s
		}
	}
	return out
}

// many has more sections than the usual form has numbers for.
func many(t *testing.T) []byte {
	var s strings.Builder
	for i := range 65300 {
		fmt.Fprintf(&s, ".section .text,\"xr\",one_only,f%d\n.globl f%[1]d\nf%[1]d: jmp f%d\n", i, (i+1)%65300)
	}
	b := compile(t, "a.s", s.String())
	if !big(b) {
		t.Fatal("it has the usual form")
	}
	return b
}

func TestMany(t *testing.T) {
	o, err := Read(many(t))
	if err != nil {
		t.Fatal(err)
	}
	at := names(o)
	for i := range 65300 {
		s := at[fmt.Sprint("f", i)]
		if s == nil || s.Section < 1 {
			t.Fatalf("f%d: %+v", i, s)
		}
		p := o.Sections[s.Section-1]
		if p.Key != s || len(p.Relocs) != 1 || o.Symbols[p.Relocs[0].Symbol].Name != fmt.Sprint("f", (i+1)%65300) {
			t.Fatalf("f%d is in %+v", i, p)
		}
	}
}

// A broken file is an error, and nothing else.
func TestDamaged(t *testing.T) {
	usual, many := compile(t, "a.cpp", source), many(t)
	for _, c := range []struct {
		b    []byte
		step int
	}{{usual, 1}, {many[:bigHeader+80], 1}, {many, len(many) / 30}} {
		for i := 0; i < len(c.b); i += c.step {
			Read(c.b[:i])
			for _, v := range []byte{0, 0x7f, 0xff} {
				was := c.b[i]
				c.b[i] = v
				Read(c.b)
				c.b[i] = was
			}
		}
	}
}
