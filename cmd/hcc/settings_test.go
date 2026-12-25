package main

import (
	"bytes"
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
	set := `{"program": "./build/game", "args": ["-level", "a b"], "build": "make game", "compile_commands": "build", "log": "hcc.log", "generate": "make protos"}`
	if err := os.WriteFile(filepath.Join(folder, "hotcraft.json"), []byte(set), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pid                             int
		line                            string
		args, build, base, db, log, cwd string
		said                            string
	}{
		{0, "", "./build/game,-level,a b", "make game", folder, folder + "/build", folder + "/hcc.log", folder,
			"hcc › from " + folder + "/hotcraft.json\n      program: ./build/game -level 'a b'\n      build: make game\n      generate: make protos\n"},
		{0, "-p out -log my.log -build ninja", "./build/game,-level,a b", "ninja", sub, sub + "/out", sub + "/my.log", folder,
			"hcc › from " + folder + "/hotcraft.json\n      program: ./build/game -level 'a b'\n      generate: make protos\n"},
		{0, "-log /my.log -- ./other -x", "./other,-x", "make game", folder, folder + "/build", "/my.log", sub,
			"hcc › from " + folder + "/hotcraft.json\n      build: make game\n      generate: make protos\n"},
		{0, "-build= -p= -log= -- ./other", "./other", "", sub, "", "", sub,
			"hcc › from " + folder + "/hotcraft.json\n      generate: make protos\n"},
		{77, "77", "77", "", sub, folder + "/build", folder + "/hcc.log", sub,
			"hcc › from " + folder + "/hotcraft.json\n      generate: make protos\n"},
	} {
		t.Run(c.line, func(t *testing.T) {
			t.Chdir(sub)
			var said bytes.Buffer
			defer func() { messages = os.Stderr }()
			messages = &said
			fs := flag.NewFlagSet("run", flag.ContinueOnError)
			db, log, build := fs.String("p", "", ""), fs.String("log", "", ""), fs.String("build", "", "")
			if err := fs.Parse(strings.Fields(c.line)); err != nil {
				t.Fatal(err)
			}
			r := &runner{pid: c.pid, db: *db, command: *build, args: fs.Args()}
			if err := r.configure(fs, log); err != nil {
				t.Fatal(err)
			}
			cwd, _ := os.Getwd()
			got := []string{strings.Join(r.args, ","), r.command, r.base, r.db, *log, cwd, os.Getenv("PWD"), said.String()}
			for i, want := range []string{c.args, c.build, c.base, c.db, c.log, c.cwd, c.cwd, c.said} {
				if got[i] != want {
					t.Errorf("%q, want %q", got[i], want)
				}
			}
		})
	}
}
