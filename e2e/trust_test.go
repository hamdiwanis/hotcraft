package e2e

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// marked has every command of the project leave a file behind, and returns
// whether one has run.
func (a *app) marked() func() bool {
	a.t.Helper()
	var db []map[string]any
	if err := json.Unmarshal([]byte(a.text("compile_commands.json")), &db); err != nil {
		a.t.Fatal(err)
	}
	marker := filepath.Join(a.t.TempDir(), "ran")
	for _, c := range db {
		c["arguments"] = append([]any{filepath.Join(a.dir, "cc.sh")}, c["arguments"].([]any)...)
	}
	b, _ := json.Marshal(db)
	a.write("compile_commands.json", string(b))
	a.write("cc.sh", "#!/bin/sh\necho >> '"+marker+"'\nexec \"$@\"\n")
	if err := os.Chmod(filepath.Join(a.dir, "cc.sh"), 0o755); err != nil {
		a.t.Fatal(err)
	}
	return func() bool { _, err := os.Stat(marker); return err == nil }
}

func (a *app) give(uid int) {
	a.t.Helper()
	if os.Geteuid() != 0 {
		a.t.Skip("only root can give files away")
	}
	if err := filepath.WalkDir(a.dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, uid, uid)
	}); err != nil {
		a.t.Fatal(err)
	}
}

// starts runs hotcraft anew.
func (a *app) starts(args ...string) {
	a.t.Helper()
	a.log, a.done = nil, make(chan error, 1)
	a.begin("", args...)
}

// TestFolderOfOthers is root in a container, with the project of a user outside.
func TestFolderOfOthers(t *testing.T) {
	t.Parallel()
	t.Run("settings", func(t *testing.T) {
		t.Parallel()
		a := build(t, "app")
		a.write("hotcraft.json", `{"program": "./app", "args": ["4"]}`)
		a.give(54321)
		a.cwd = a.dir
		a.starts("run", "-v")
		a.waitLog("watching")
		a.patched(a.edit("main.cpp", `return "v1"`, `return "v2"`), "label()")
		a.want(a.next(), "label", "v2")
	})
	t.Run("build", func(t *testing.T) {
		t.Parallel()
		a := project(t, "make")
		a.give(54321)
		a.running("make")
		a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
		a.want(a.next(), "label", "v2")
	})
	t.Run("test", func(t *testing.T) {
		t.Parallel()
		a := tests(t, "ninja")
		a.give(54321)
		if out, said, code := a.once(bin, "test", "tests/shapes_test.cpp", "--", "shapes"); code != 0 || !strings.Contains(out, "area=120") {
			t.Fatalf("status %d: %s\n%s", code, out, said)
		}
		a.compiled()
		file := filepath.Join(a.dir, "build", "build.ninja")
		if err := os.Chown(file, 54322, 54322); err != nil {
			t.Fatal(err)
		}
		if out, said, code := a.once(bin, "test", "tests/shapes_test.cpp", "--", "shapes"); code == 0 || !strings.Contains(said, file+" belongs to user 54322, so hcc doesn't run the commands in it") || a.compiled() != "" {
			t.Errorf("status %d: %s\n%s", code, out, said)
		}
	})
	t.Run("elsewhere", func(t *testing.T) {
		t.Parallel()
		a := build(t, "app")
		a.give(54321)
		a.starts("run", "-v", "--", filepath.Join(a.dir, "app"), "4")
		a.waitLog("watching")
		a.patched(a.edit("main.cpp", `return "v1"`, `return "v2"`), "label()")
		a.want(a.next(), "label", "v2")
	})
}

func TestDatabaseForAll(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	ran := a.marked()
	path := filepath.Join(a.dir, "compile_commands.json")
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	a.cwd = t.TempDir()
	a.starts("run", "--", filepath.Join(a.dir, "app"), "4")
	a.turnedAway("every user can write to "+path, "chmod o-w", "with -p "+a.dir)
	if err := os.Mkdir(filepath.Join(a.dir, "mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	a.write("mine/a_test.cpp", "int main() {}\n")
	a.starts("test", filepath.Join(a.dir, "mine", "a_test.cpp"))
	a.turnedAway("every user can write to "+path, "with -p")
	if ran() {
		t.Error("hcc ran a command that every user can change")
	}
	a.starts("run", "-v", "-p", a.dir, "--", filepath.Join(a.dir, "app"), "4")
	a.waitLog("watching")
	a.patched(a.edit("main.cpp", `return "v1"`, `return "v2"`), "label()")
	if !strings.Contains(a.snapshot(&a.cc)[0], "cc.sh") {
		t.Error("another compiler ran")
	}
}
