package e2e

import (
	"cmp"
	"os"
	"runtime"
	"testing"
)

// A thread goes back into the bytes that a jump would replace when the signal
// handler ends that interrupted it there.
func TestParked(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("a jump replaces one instruction, so no thread can be in the middle")
	}
	for _, c := range [][2]string{{"handler", ""}, {"nested", ""}, {"handler", "signals"}, {"nested", "signals"}} {
		how, pause := c[0], c[1]
		t.Run(how+pause, func(t *testing.T) {
			t.Parallel()
			a := buildWith(t, "parked", func(string) []string { return []string{"-g", "-Os", "-fcf-protection=none"} })
			a.cwd, a.env = a.dir, []string{"HOTCRAFT_PAUSE=" + cmp.Or(pause, os.Getenv("HOTCRAFT_PAUSE"))}
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, how)
			var before state
			a.poll("a thread to be parked", func() bool { before = a.next(); return before["parked"] == "1" })
			if at := before.num("at"); at <= 0 || at >= 5 {
				t.Fatalf("it is parked at %d, which isn't in the jump's way", at)
			}
			a.saves("a thread stayed at the start of a function being replaced", "main.cpp", "*p + 1", "*p + 2")
			a.want(a.next(), "pid", before["pid"], "sum", before["sum"])
			a.touch("go")
			a.poll("the thread to go on", func() bool { return a.next()["parked"] == "0" })
			a.saves("✓ patched", "main.cpp", "*p + 2", "*p + 3")
			a.poll("the new code", func() bool { return a.next()["sum"] == "4" })
			a.want(a.next(), "pid", before["pid"])
		})
	}
}

func TestParkedCoroutine(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("a jump replaces one instruction, so no thread can be in the middle")
	}
	for pause, want := range map[string]string{"": "✓ patched", "signals": "can't see where a thread comes back to"} {
		if os.Getenv("HOTCRAFT_PAUSE") != pause && pause == "" {
			continue
		}
		t.Run(pause, func(t *testing.T) {
			t.Parallel()
			a := buildWith(t, "parked", func(string) []string { return []string{"-g", "-Os"} })
			a.cwd, a.env = a.dir, []string{"HOTCRAFT_PAUSE=" + pause}
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, "coroutine")
			a.poll("the coroutine to run", func() bool { return a.next()["sum"] == "2" })
			pid := a.next()["pid"]
			a.saves(want, "main.cpp", "*p + 1", "*p + 2")
			st := a.next()
			a.want(st, "pid", pid)
			if pause != "" {
				a.want(st, "sum", "2")
			}
		})
	}
}
