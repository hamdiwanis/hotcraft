package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// aside runs a program without hotcraft.
func (a *app) aside(program ...string) (pid string) {
	a.t.Helper()
	cmd := exec.Command(program[0], program[1:]...)
	if err := cmd.Start(); err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	return itoa(cmd.Process.Pid)
}

// lacks counts how often hotcraft said that a process doesn't have the patches.
func (a *app) lacks(pid string) (n int) {
	for _, l := range a.snapshot(&a.log) {
		if strings.Contains(l, "have the patches") && slices.Contains(strings.Fields(strings.ReplaceAll(l, ",", "")), pid) {
			n++
		}
	}
	return n
}

// Instances that hcc didn't start are named if they lack the patches.
func testInstances(t *testing.T, a *app, program []string, first, second func()) {
	t.Helper()
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir}, program...)
	a.waitLog("watching")
	older := a.aside(program...)
	first()
	later := a.aside(program...)
	for _, pid := range []string{older, later} {
		a.poll("hotcraft to name process "+pid, func() bool { return a.lacks(pid) > 0 })
	}

	a.sh("sh", filepath.Join(a.dir, "build.sh"))
	hour := time.Now().Add(-time.Hour)
	if a.count("build.sh", "libengine") > 0 { // only the library has the change
		if err := os.Chtimes(program[0], hour, hour); err != nil {
			t.Fatal(err)
		}
	}
	newer := a.aside(program...)
	time.Sleep(5 * time.Second)
	if a.lacks(newer) > 0 {
		t.Error("an instance of a new build is said to lack the patches")
	}
	second()
	a.poll("hotcraft to name process "+newer, func() bool { return a.lacks(newer) > 0 })
	if n := a.lacks(later); n != 1 {
		t.Errorf("process %s was named %d times", later, n)
	}
}

func TestInstances(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	testInstances(t, a, []string{filepath.Join(a.dir, "client"), a.dir},
		func() { a.patched(a.edit("shared.c", "x * 2", "x * 3"), "twice") },
		func() { a.patched(a.edit("shared.c", "x * 3", "x * 4"), "twice") })
}

func TestInstancesLibrary(t *testing.T) {
	t.Parallel()
	a := buildSharing(t, "app")
	testInstances(t, a, []string{filepath.Join(a.dir, "app"), a.dir, "main"},
		func() { a.patched(a.edit("engine.cpp", "return 1;", "return 2;"), "power()") },
		func() { a.patched(a.edit("engine.cpp", "return 2;", "return 3;"), "power()") })
}
