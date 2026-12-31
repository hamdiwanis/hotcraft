package control

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// listen starts a server that answers like hcc, in a folder named like one of
// this process.
func listen(t *testing.T) (*Server, string) {
	t.Helper()
	tmp, err := os.MkdirTemp("", "hc") // t.TempDir is too long for a socket on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	t.Setenv("TMPDIR", tmp)
	dir, err := os.MkdirTemp("", fmt.Sprintf("hotcraft-%d-", os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	s, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for c := range s.Calls() {
			var args struct{ N int }
			if err := c.Args(&args); err != nil {
				c.Answer(nil, err)
				continue
			}
			switch c.Cmd {
			case "double":
				c.Answer(map[string]int{"n": 2 * args.N}, nil)
			case "nothing", "watch":
				c.Answer(nil, nil)
			case "never":
			default:
				c.Answer(nil, errors.New("no command "+c.Cmd))
			}
		}
	}()
	t.Cleanup(func() {
		if !s.closed {
			s.Close()
		}
	})
	return s, dir
}

func TestCall(t *testing.T) {
	s, dir := listen(t)
	if fi, err := os.Stat(filepath.Join(dir, "control")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the socket's mode: %v %v", fi.Mode(), err)
	}
	all := Sessions()
	if len(all) != 1 || all[0].PID != os.Getpid() {
		t.Fatalf("found %v", all)
	}
	var got struct{ N int }
	if err := all[0].Call("double", map[string]any{"n": 21}, &got, 0); err != nil || got.N != 42 {
		t.Errorf("got %v %v", got, err)
	}
	if err := all[0].Call("nothing", nil, nil, 0); err != nil {
		t.Error(err)
	}
	if err := all[0].Call("dance", nil, nil, 0); err == nil || err.Error() != "no command dance" {
		t.Errorf("a wrong command: %v", err)
	}
	if err := all[0].Call("never", nil, nil, 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "didn't answer") {
		t.Errorf("no answer: %v", err)
	}
	s.Close()
	if err := all[0].Call("nothing", nil, nil, 0); !errors.Is(err, ErrGone) {
		t.Errorf("after the end: %v", err)
	}
}

func TestAgain(t *testing.T) {
	s, dir := listen(t)
	for _, gone := range []string{dir, filepath.Join(dir, "control"), dir} {
		if err := os.RemoveAll(gone); err != nil {
			t.Fatal(err)
		}
		s.Again()
		os.Mkdir(dir, 0o700)
		s.Again()
		all := Sessions()
		if len(all) != 1 {
			t.Fatalf("found %v", all)
		}
		if err := all[0].Call("nothing", nil, nil, 10*time.Second); err != nil {
			t.Error(err)
		}
	}
	was := s.l
	if s.Again(); s.l != was {
		t.Error("it was there")
	}
	(*Server)(nil).Again()
}

func TestSessionsOfOthers(t *testing.T) {
	_, dir := listen(t)
	tmp := filepath.Dir(dir)
	gone := filepath.Join(tmp, "hotcraft-999999999-1")
	open := filepath.Join(tmp, fmt.Sprintf("hotcraft-%d-2", os.Getpid()))
	link := filepath.Join(tmp, fmt.Sprintf("hotcraft-%d-3", os.Getpid()))
	os.Mkdir(gone, 0o700)
	os.WriteFile(filepath.Join(gone, "control"), nil, 0o600)
	os.Mkdir(open, 0o755)
	os.WriteFile(filepath.Join(open, "control"), nil, 0o600)
	os.Symlink(dir, link)
	if all := Sessions(); len(all) != 1 || filepath.Dir(all[0].path) != dir {
		t.Errorf("found %v", all)
	}
	if os.Geteuid() == 0 {
		os.Chown(dir, 12345, 0)
		if all := Sessions(); len(all) != 0 {
			t.Errorf("another user's folder: %v", all)
		}
	}
}

func dial(t *testing.T, dir, line string) (net.Conn, *bufio.Scanner) {
	t.Helper()
	c, err := net.Dial("unix", filepath.Join(dir, "control"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintln(c, line)
	return c, bufio.NewScanner(c)
}

func TestWatch(t *testing.T) {
	s, dir := listen(t)
	c, in := dial(t, dir, `{"cmd":"nothing"}`)
	in.Scan()
	fmt.Fprintln(c, `{"cmd":"watch"}`)
	if in.Scan(); in.Text() != `{"ok":true}` {
		t.Errorf("reply %s", in.Text())
	}
	s.Emit(Event{Event: "patched", Functions: []string{"label()"}, Duration: 1.5})
	in.Scan()
	var e Event
	json.Unmarshal(in.Bytes(), &e)
	at, err := time.Parse(time.RFC3339, e.Time)
	if err != nil || !strings.HasSuffix(e.Time, "Z") || time.Since(at).Abs() > time.Minute {
		t.Errorf("time %q: %v", e.Time, err)
	}
	if want := `{"version":1,"time":"` + e.Time + `","event":"patched","functions":["label()"],"duration_ms":1.5}`; in.Text() != want {
		t.Errorf("event %s\nwant  %s", in.Text(), want)
	}
	zero := 0
	s.Emit(Event{Version: Version, Time: "now", Event: "exited", Code: &zero, Diagnostics: Diagnostics{Errors: []Diagnostic{}}})
	s.Close()
	if in.Scan(); in.Text() != `{"version":1,"time":"now","event":"exited","errors":[],"code":0}` {
		t.Errorf("the last event is %q", in.Text())
	}
	if in.Scan() {
		t.Errorf("more: %s", in.Text())
	}
	s.Emit(Event{Event: "message"})
}

func TestSlowWatcher(t *testing.T) {
	s, dir := listen(t)
	_, slow := dial(t, dir, `{"cmd":"watch"}`)
	slow.Scan()
	dead, in := dial(t, dir, `{"cmd":"watch"}`)
	in.Scan()
	dead.Close()
	_, good := dial(t, dir, `{"cmd":"watch"}`)
	good.Scan()
	t0 := time.Now()
	for i := range 2000 {
		s.Emit(Event{Event: "message", Message: strings.Repeat("x", 10000)})
		if !good.Scan() {
			t.Fatalf("a watcher that reads lost event %d", i)
		}
	}
	s.mu.Lock()
	n := len(s.feeds)
	s.mu.Unlock()
	if n != 1 {
		t.Errorf("%d watchers are left", n)
	}
	s.Close()
	if d := time.Since(t0); d > 4*time.Second {
		t.Errorf("held up for %v", d)
	}
}

func TestBadRequest(t *testing.T) {
	_, dir := listen(t)
	_, in := dial(t, dir, "restart")
	in.Scan()
	var r struct {
		OK    bool
		Error string
	}
	if err := json.Unmarshal(in.Bytes(), &r); err != nil || r.OK || !strings.Contains(r.Error, "JSON") {
		t.Errorf("reply %s", in.Text())
	}
}

func TestNilServer(t *testing.T) {
	var s *Server
	s.Emit(Event{})
	select {
	case <-s.Calls():
		t.Error("a call from nowhere")
	default:
	}
	s.Close()
}

func TestDiagnostics(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.cpp"), nil, 0o600)
	main := filepath.Join(dir, "main.cpp")
	got := Diagnose("In file included from main.cpp:1:\n"+
		"/inc/app.h:7:12: error: expected ';' after return statement\n"+
		"    7 |   return 1\n"+
		"main.cpp: In function 'int f()':\n"+
		"main.cpp:3:9: warning: unused variable 'x' [-Wunused-variable]\n"+
		"\x1b[01m\x1b[Kmain.cpp:4:5:\x1b[m\x1b[K \x1b[01;31m\x1b[Kerror: \x1b[m\x1b[K'\x1b[01m\x1b[Ky\x1b[m\x1b[K' was not declared\r\n"+
		"main.cpp:2:1: note: declared here\n"+
		"main.cpp:1:10: fatal error: no.h: No such file or directory\n"+
		"main.cpp:1:10: fatal error: no.h: No such file or directory\n"+
		"main.cpp:9: error: without a column\n"+
		"elsewhere.cpp:1:1: error: nobody knows this file\n"+
		"main.cpp:5:1: note: about the unknown one\n"+
		"make: *** [Makefile:4: main.o] Error 1\n", t.TempDir(), dir)
	want := Diagnostics{
		Errors: []Diagnostic{
			{"/inc/app.h", 7, 12, "expected ';' after return statement", nil},
			{main, 4, 5, "'y' was not declared", []Diagnostic{{main, 2, 1, "declared here", nil}}},
			{main, 1, 10, "no.h: No such file or directory", nil},
			{main, 9, 0, "without a column", nil},
		},
		Warnings: []Diagnostic{{main, 3, 9, "unused variable 'x' [-Wunused-variable]", nil}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	got.Add(want)
	got.Add(Diagnostics{Errors: []Diagnostic{{main, 9, 0, "another", nil}}})
	if len(got.Errors) != 5 || len(got.Warnings) != 1 {
		t.Errorf("together %v", got)
	}
}

// Both compilers are asked, because they count differently.
func TestColumns(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := "int f() {\n\treturn nope1;\n\t\tint x = nope2;\n  /* \u00e9\u4e2d */ int y = nope3;\n \tint z = nope4;\n\treturn 1 +;\n}\n"
	file := filepath.Join(dir, "a.c")
	os.WriteFile(file, []byte(source), 0o600)
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	cmd := exec.Command(cc, "-c", "a.c", "-o", os.DevNull)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("it compiles")
	}
	lines := strings.Split(source, "\n")
	seen := map[int]bool{}
	for _, d := range Diagnose(string(out), dir).Errors {
		seen[d.Line] = true
		want := strings.Index(lines[d.Line-1], "nope") + 1
		if want == 0 {
			want = strings.Index(lines[d.Line-1], ";") + 1
		}
		if d.Column != want {
			t.Errorf("line %d: column %d, want %d", d.Line, d.Column, want)
		}
	}
	if len(seen) != 5 {
		t.Errorf("errors are missing: %v\n%s", seen, out)
	}
	if got := bytesTo("\tx", 2); got != 2 {
		t.Errorf("a column of an older gcc became %d", got)
	}
}
