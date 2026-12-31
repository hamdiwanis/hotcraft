package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigure(t *testing.T) {
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(folder, "src")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	set := `{"program": "./build/game", "args": ["-level", "a b"], "exe": "build/engine", "build": "make game", "compile_commands": "build", "log": "hcc.log", "generate": "make protos", "on_patch": "make check", "notify": true}`
	if err := os.WriteFile(filepath.Join(folder, "hotcraft.json"), []byte(set), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pid                             int
		line                            string
		args, build, base, db, log, cwd string
		exe                             string
		said                            string
	}{
		{0, "", "./build/game,-level,a b", "make game", folder, folder + "/build", folder + "/hcc.log", folder, folder + "/build/engine",
			"hcc › from " + folder + "/hotcraft.json\n      program: ./build/game -level 'a b'\n      build: make game\n      on_patch: make check\n      generate: make protos\n"},
		{0, "-p out -log my.log -build ninja -exe tool", "./build/game,-level,a b", "ninja", sub, sub + "/out", sub + "/my.log", folder, sub + "/tool",
			"hcc › from " + folder + "/hotcraft.json\n      program: ./build/game -level 'a b'\n      on_patch: make check\n      generate: make protos\n"},
		{0, "-log /my.log -- ./other -x", "./other,-x", "make game", folder, folder + "/build", "/my.log", sub, "",
			"hcc › from " + folder + "/hotcraft.json\n      build: make game\n      on_patch: make check\n      generate: make protos\n"},
		{0, "-build= -p= -log= -on-patch=true -- ./other", "./other", "", sub, "", "", sub, "",
			"hcc › from " + folder + "/hotcraft.json\n      generate: make protos\n"},
		{77, "77", "77", "", sub, folder + "/build", folder + "/hcc.log", sub, "",
			"hcc › from " + folder + "/hotcraft.json\n      on_patch: make check\n      generate: make protos\n"},
	} {
		t.Run(c.line, func(t *testing.T) {
			t.Chdir(sub)
			text := said(t)
			fs := flag.NewFlagSet("run", flag.ContinueOnError)
			db, log, build := fs.String("p", "", ""), fs.String("log", "", ""), fs.String("build", "", "")
			fs.String("on-patch", "", "")
			exe := fs.String("exe", "", "")
			if err := fs.Parse(strings.Fields(c.line)); err != nil {
				t.Fatal(err)
			}
			r := &runner{pid: c.pid, db: *db, command: *build, exe: *exe, args: fs.Args()}
			if err := r.configure(fs, log); err != nil {
				t.Fatal(err)
			}
			cwd, _ := os.Getwd()
			got := []string{strings.Join(r.args, ","), r.command, r.base, r.db, *log, cwd, os.Getenv("PWD"), r.exe, text()}
			for i, want := range []string{c.args, c.build, c.base, c.db, c.log, c.cwd, c.cwd, c.exe, c.said} {
				if got[i] != want {
					t.Errorf("%q, want %q", got[i], want)
				}
			}
		})
	}
}
