package compdb

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTakeModules(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("base.cppm", "// import wrong;\nexport module my.base;\n")
	write("part.cppm", "module calc : part;\nimport my.base;\n")
	write("calc.cppm", "module;\n#include <x>\nexport module calc;\nexport import :part;\nimport std;\n")
	write("impl.cpp", "module calc;\n")
	write("plain.cpp", "import calc;\n")
	write("one.cppm", "export module one;\nimport two;\n")
	write("early.cpp", "export module early;\nimport calc;\n")
	write("soon.cpp", "import early;\n")
	write("two.cppm", "export module two;\nimport one;\n")
	write("calc.modmap", "-x c++-module\n-fmodule-output=o/calc.pcm\n-fmodule-file=calc:part=o/part.pcm\n-fmodule-file=std=/lib/std.pcm\n")
	write("impl.map", "$root o\ncalc calc.gcm\nother other.gcm\n")
	var db []map[string]any
	for _, c := range []string{
		"start.S", "-fmodule-output=o/base.pcm base.cppm", "part.cppm", "@calc.modmap calc.cppm",
		"-fmodules-ts -fmodule-mapper=impl.map impl.cpp", "plain.cpp", "one.cppm", "two.cppm",
		"@o/early.modmap early.cpp", "@o/soon.modmap soon.cpp", "@o/options early.cpp",
	} {
		args := append([]string{"c++", "-DX"}, strings.Fields(c)...)
		db = append(db, map[string]any{"directory": dir, "file": args[len(args)-1], "arguments": args})
	}
	b, _ := json.Marshal(db)
	write("compile_commands.json", string(b))
	entries, err := Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		s := filepath.Base(e.Source) + ": " + e.Module + " <-"
		for _, m := range e.Imports {
			switch {
			case m.From != nil:
				s += " " + m.Name + " from " + filepath.Base(m.From.Source)
			case m.File != "":
				s += " " + m.Name + " in " + strings.TrimPrefix(m.File, dir+"/")
			default:
				s += " " + m.Name + "?"
			}
		}
		got = append(got, s+" | "+strings.Join(e.Args[2:], " "))
	}
	want := []string{
		"base.cppm: my.base <- | base.cppm",
		"part.cppm: calc:part <- my.base from base.cppm | part.cppm",
		"calc.cppm: calc <- calc:part from part.cppm std in /lib/std.pcm | -x c++-module calc.cppm",
		"impl.cpp:  <- calc from calc.cppm other in o/other.gcm | -fmodules-ts impl.cpp",
		"plain.cpp:  <- | plain.cpp",
		"one.cppm: one <- two from two.cppm | one.cppm",
		"two.cppm: two <- one? | two.cppm",
		"early.cpp: early <- calc from calc.cppm | -x c++-module early.cpp",
		"soon.cpp:  <- early from early.cpp | soon.cpp",
		"early.cpp:  <- | @o/options early.cpp",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if entries[1].Imports[0].From != &entries[0] {
		t.Error("an import wouldn't get the options that the settings add")
	}
	write("late.cpp", "import calc;\n")
	late := entries[3].For(filepath.Join(dir, "late.cpp"))
	if late.Join(entries); len(late.Imports) != 1 || late.Imports[0].From != &entries[2] || late.hash == "" {
		t.Errorf("a new file has %+v", late.modules)
	}
	calc := entries[2]
	if calc.Plain() {
		t.Error("an old result would come back although an imported module changed")
	}
	for text, want := range map[string]bool{
		"module;\n#include <y>\nexport module calc;\nexport import :part;\nimport std;\nint x;\n": false,
		"module;\nexport module calc;\nexport import :part;\n":                                    true,
		"module;\nexport module calc;\nimport :part;\nimport std;\n":                              true,
		"module;\nmodule calc;\nexport import :part;\nimport std;\n":                              true,
	} {
		if write("calc.cppm", text); calc.Rewired() != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
}

func TestRelink(t *testing.T) {
	load := func() []Entry {
		entries := []Entry{
			{Source: "/a.cppm", Args: []string{"c++", "-c", "/a.cppm"}, modules: modules{Module: "a", Modular: true}},
			{Source: "/b.cpp", Args: []string{"c++", "-c", "/b.cpp"}, modules: modules{Modular: true}},
		}
		entries[1].Imports = []Import{{Name: "a", From: &entries[0]}, {Name: "std", File: "/std.pcm"}}
		return entries
	}
	all := append(load()[:1:1], load()[1:]...)
	Relink(all)
	if m := all[1].Imports; m[0].From != &all[0] || m[1].From != nil || m[1].File != "/std.pcm" {
		t.Errorf("%+v", m)
	}
}
