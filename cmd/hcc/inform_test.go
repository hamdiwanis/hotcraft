package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
)

func said(t *testing.T) func() string {
	f, err := os.Create(filepath.Join(t.TempDir(), "said"))
	if err != nil {
		t.Fatal(err)
	}
	messages = f
	t.Cleanup(func() { messages = os.Stderr; f.Close() })
	return func() string {
		b, _ := os.ReadFile(f.Name())
		return string(b)
	}
}

func TestNoNotifier(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	text := said(t)
	i := informer{notify: true}
	i.start()()
	if !strings.Contains(text(), "neither notify-send nor osascript") {
		t.Error(text())
	}
}

func TestInform(t *testing.T) {
	text := said(t)
	dir := t.TempDir()
	r := &runner{args: []string{"app"}, informer: informer{folder: dir, command: `printf '%s %s %s\n' "$HOTCRAFT_RESULT" "${#HOTCRAFT_TEXT}" "$HOTCRAFT_FUNCTIONS" >> out; [ "$HOTCRAFT_RESULT" != error ]`}}
	stop := r.informer.start()
	for _, e := range []control.Event{
		{Event: "watching"}, {Event: "patched"}, {Event: "not_run"}, {Event: "now_ran"}, {Event: "unchanged"}, {Event: "building"}, {Event: "crashed"}, {Event: "still_running"}, {Event: "still_using"}, {Event: "message"},
		{Event: "refused"}, {Event: "error"}, {Event: "restarting"}, {Event: "restarting", Files: []string{"a.h"}}, {Event: "watching", Duration: 1}, {Event: "compile_error"},
	} {
		e.Message, e.Functions = "x\x00"+strings.Repeat("é", 100_000), []string{"f(int)", "g()"}
		r.inform(e)
	}
	stop()
	out, _ := os.ReadFile(filepath.Join(dir, "out"))
	want := ""
	for _, kind := range []string{"patched", "not_run", "refused", "error", "refused", "restarted", "error"} {
		want += kind + " N f(int)\ng()\n"
	}
	got := strings.NewReplacer(" 32767 ", " N ", " 16384 ", " N ").Replace(string(out)) // bytes or letters, by shell
	if got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if strings.Count(text(), "the -on-patch command failed: exit status 1") != 1 {
		t.Error(text())
	}
}

func TestInformEnds(t *testing.T) {
	text := said(t)
	dir := t.TempDir()
	r := &runner{args: []string{"app"}, informer: informer{folder: dir, command: `echo $$ > pid; sleep 60; true`}}
	stop := r.informer.start()
	for range 105 {
		r.inform(control.Event{Event: "patched"})
	}
	var pid int
	for end := time.Now().Add(30 * time.Second); pid == 0 && time.Now().Before(end); time.Sleep(time.Millisecond) {
		out, _ := os.ReadFile(filepath.Join(dir, "pid"))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(out)))
	}
	stop()
	if err := syscall.Kill(pid, 0); pid == 0 || !errors.Is(err, syscall.ESRCH) {
		t.Errorf("the command %d goes on: %v", pid, err)
	}
	if !strings.Contains(text(), "is too slow") || strings.Contains(text(), "failed") {
		t.Error(text())
	}
}
