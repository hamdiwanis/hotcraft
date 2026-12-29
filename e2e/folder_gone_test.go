package e2e

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Something cleans the folder for temporary files while hcc runs.
func TestFolderGone(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	tmp := temporary(t)
	a.env = append(a.env, "TMPDIR="+tmp, "HOTCRAFT_RESTART=build")
	first := a.running("make")
	clean := func() {
		t.Helper()
		all, _ := filepath.Glob(filepath.Join(tmp, "hotcraft-*"))
		if len(all) == 0 {
			t.Fatal("hcc has no folder")
		}
		for _, d := range all {
			os.RemoveAll(d)
		}
	}

	clean()
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.want(a.next(), "pid", first["pid"])
	clean()
	second := a.restarted(first, "shape.h", "int side;", "int side, more;")
	clean()
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")

	clean()
	a.poll("a new socket", func() bool {
		all, _ := filepath.Glob(filepath.Join(tmp, "hotcraft-*", "control"))
		return len(all) == 1
	})
	if said, _ := a.in("status", "-pid", strconv.Itoa(a.cmd.Process.Pid)); !strings.Contains(said, second["pid"]) {
		t.Errorf("status: %s", said)
	}

	// What hcc compiles in the background may just write there.
	a.poll("no folder for temporary files", func() bool { return os.RemoveAll(tmp) == nil })
	said := a.edit("shape.h", "int side, more;", "int side, more, still;")
	if !strings.Contains(said, "goes on with its old code") {
		a.waitLog("goes on with its old code")
	}
	a.want(a.next(), "pid", second["pid"])
}
