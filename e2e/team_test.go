package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// buildPair builds a server and its client. The compiler and the build write
// down when they are called.
func buildPair(t *testing.T) *app {
	t.Helper()
	dir := tempDir(t)
	a := &app{t: t, dir: dir, done: make(chan error, 1)}
	write := func(name, text string, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob("testdata/pair/*")
	for _, f := range files {
		b, _ := os.ReadFile(f)
		write(filepath.Base(f), string(b), 0o644)
	}
	cc, err := exec.LookPath(env("CC", "cc"))
	if err != nil {
		t.Fatal(err)
	}
	write("cc", "#!/bin/sh\necho \"$@\" >> '"+dir+"/compiled'\nexec '"+cc+"' \"$@\"\n", 0o755)
	script := `set -e
cd '` + dir + `'
mkdir building || echo overlap >> overlaps
echo built >> builds
[ ! -e slow ] || sleep 0.5
[ ! -e broken ] || { rmdir building; echo this build is broken; exit 3; }
`
	var db []map[string]any
	for _, n := range []string{"server", "client", "shared"} {
		args := []string{filepath.Join(dir, "cc"), "-g", "-O0", "-c", n + ".c", "-o", n + ".o"}
		db = append(db, map[string]any{"directory": dir, "file": n + ".c", "arguments": args})
		script += "[ " + n + ".o -nt " + n + ".c ] && [ " + n + ".o -nt proto.h ] || " + strings.Join(args, " ") + "\n"
	}
	for _, n := range []string{"server", "client"} {
		script += "./cc -g -o " + n + ".new " + n + ".o shared.o\nmv " + n + ".new " + n + "\n"
	}
	write("build.sh", script+"rmdir building\n", 0o644)
	b, _ := json.Marshal(db)
	write("compile_commands.json", string(b), 0o644)
	a.sh("sh", "build.sh")
	return a
}

// startPair starts the server and clients with these names.
func (a *app) startPair(mode string, flags []string, clients ...string) {
	a.t.Helper()
	flags = append([]string{"-p", a.dir}, flags...)
	for _, c := range clients {
		flags = append(flags, "-and", "'"+a.dir+"/client' '"+a.dir+"' "+c)
	}
	a.launch(mode, flags, filepath.Join(a.dir, "server"), a.dir)
	a.waitLog("server: watching")
	for i := range clients {
		name := "client"
		if i > 0 {
			name += " " + itoa(i+1)
		}
		a.waitLog(name + ": watching")
	}
	for _, c := range clients {
		a.agree(c)
	}
}

func (a *app) buildFlags() []string { return []string{"-build", "sh '" + a.dir + "/build.sh'"} }

// agree waits until a client and the server have the same version.
func (a *app) agree(client string) (server, st state) {
	a.t.Helper()
	a.poll(client+" to agree with the server", func() bool {
		server, st = a.from("server"), a.from(client)
		return st["peer"] == st["version"] && st["version"] == server["version"] && st["twice"] == server["twice"]
	})
	return server, st
}

func (a *app) count(file, text string) int {
	b, _ := os.ReadFile(filepath.Join(a.dir, file))
	return strings.Count(string(b), text)
}

func (a *app) went(was, now state) {
	a.t.Helper()
	if was["pid"] != now["pid"] || now.num("n") <= was.num("n") {
		a.t.Errorf("%s lost its state: %v, then %v", was["name"], was, now)
	}
}

func TestPair(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.startPair("off", nil, "client", "second", "third")
	server, client := a.agree("client")
	a.want(client, "version", "1", "twice", "42")
	for _, n := range []string{"server", "client", "client 2", "client 3"} {
		a.waitLogNote(n + ": compiled every file once")
	}

	before := a.count("compiled", "shared.c")
	a.patched(a.edit("shared.c", "x * 2", "x * 3"), "twice in server, client, client 2, client 3")
	if n := a.count("compiled", "shared.c") - before; n != 1 {
		t.Errorf("shared.c was compiled %d times", n)
	}
	for _, c := range []string{"client", "second", "third"} {
		_, st := a.agree(c)
		a.want(st, "twice", "63", "version", "1")
	}
	now, st := a.agree("client")
	a.went(server, now)
	a.went(client, st)

	before, other := a.count("compiled", "server.c"), a.count("compiled", "client.c")
	a.patched(a.edit("proto.h", "return 1;", "return 2;"), "version in server, client, client 2, client 3")
	if n, m := a.count("compiled", "server.c")-before, a.count("compiled", "client.c")-other; n != 1 || m != 1 {
		t.Errorf("server.c was compiled %d times and client.c %d times", n, m)
	}
	_, st = a.agree("client")
	a.want(st, "version", "2")

	// Files of one program.
	a.patched(a.edit("client.c", "return view.width;", "return view.width + 1;"), "width in client, client 2, client 3")
	a.want(a.from("client"), "width", "81")
	a.patched(a.edit("server.c", "answered++;", "answered += 2;"), "answer in server")

	// A mistake is reported once, and holds all.
	from := len(a.snapshot(&a.log))
	if said := a.edit("shared.c", "x * 3", "x * nothing"); strings.Count(said, "compile error") != 1 {
		t.Errorf("want one error: %s", said)
	}
	a.edit("proto.h", "return 2;", "return 3;")
	time.Sleep(200 * time.Millisecond)
	if log := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Contains(log, "✓") {
		t.Errorf("a mistake in one file: %s", log)
	}
	a.edit("shared.c", "x * nothing", "x * 3")
	a.waitLogFrom(from, "✓ patched version in server, client, client 2, client 3")
	_, st = a.agree("third")
	a.want(st, "version", "3", "twice", "63")

	out, err := a.hccArgs("status", "-pid", itoa(a.cmd.Process.Pid))
	if err != nil || strings.Count(out, "patched since it started: ") != 4 || !strings.Contains(out, "twice, version, answer") {
		t.Errorf("status: %v %s", err, out)
	}
	if out, err := a.hcc("restart"); err == nil || !strings.Contains(out, "choose one with -pid") {
		t.Errorf("restart of all: %v %s", err, out)
	}

	// One that starts again gets the others' patches at once.
	second, third := a.from("second"), a.from("third")
	from = len(a.snapshot(&a.log))
	if out, err := a.hccArgs("restart", "-pid", second["pid"]); err != nil {
		t.Errorf("restart: %v %s", err, out)
	}
	a.waitLogFrom(from, "client 2: restarted")
	_, now = a.agree("second")
	a.want(now, "version", "3", "twice", "63", "width", "81")
	if now["pid"] == second["pid"] {
		t.Errorf("still the old process: %v", now)
	}
	a.went(third, a.from("third"))
}

// refusedBy is edit for a save that the client refuses. Each program has its say, the
// server maybe twice.
func (a *app) refusedBy(refusal, file string, pairs ...string) string {
	a.t.Helper()
	from := len(a.snapshot(&a.log))
	a.edit(file, pairs...)
	a.waitLogFrom(a.after(from, refusal), "server: the old code stays until client has the change too")
	return strings.Join(a.snapshot(&a.log)[from:], "\n")
}

// A change that only one of the programs can't take reaches none of them.
func TestPairRefused(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.startPair(os.Getenv("HOTCRAFT_FAST"), nil, "client")
	server, client := a.agree("client")

	stays := func(said string) {
		t.Helper()
		for _, s := range []string{"client: not patched, a restart is needed: type hcc restart", "the layout of view changed", "server: the old code stays until client has the change too"} {
			if !strings.Contains(said, s) {
				t.Errorf("want %q: %s", s, said)
			}
		}
		if strings.Contains(said, "✓") {
			t.Errorf("one was patched: %s", said)
		}
		time.Sleep(100 * time.Millisecond)
		now, st := a.agree("client")
		a.want(st, "version", "1")
		a.want(now, "disagreed", "0")
	}
	stays(a.refusedBy("client: not patched", "proto.h", "int width;", "int width, height;", "return 1;", "return 2;"))
	stays(a.refusedBy("client: not patched", "server.c", "answered++;", "answered += 2;"))

	said := a.edit("proto.h", "int width, height;", "int width;")
	a.patched(said, "answer, version in server; version in client")
	now, st := a.agree("client")
	a.want(st, "version", "2")
	a.went(server, now)
	a.went(client, st)

	// A mistake in one of two files that were saved together holds both.
	source, _ := os.ReadFile(filepath.Join(a.dir, "client.c"))
	broken := strings.Replace(string(source), "view.width;", "view.nothing;", 1)
	os.WriteFile(filepath.Join(a.dir, "client.c"), []byte(broken), 0o644)
	a.edit("proto.h", "return 2;", "return 3;")
	from := len(a.snapshot(&a.log))
	a.edit("server.c", "answered += 2;", "answered += 1;")
	time.Sleep(200 * time.Millisecond)
	if log := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Contains(log, "✓") {
		t.Errorf("only the server was patched: %s", log)
	}
	a.edit("client.c", "view.nothing;", "view.width;")
	a.waitLogFrom(from, "✓ patched answer, version in server; version in client")
	a.agree("client")

	// What only the client is built from doesn't concern the server.
	if said := a.edit("client.c", "struct view view = {80};", "long view = 80;", "view.width", "(int)view"); strings.Contains(said, "server: the old code stays") || !strings.Contains(said, "client: not patched") {
		t.Errorf("want a refusal for the client only: %s", said)
	}
	a.patched(a.edit("server.c", "answered += 1;", "answered += 3;"), "answer in server")
}

// TestPairStopped has a program that is done with a save, and one that can't take
// part because it is stopped.
func TestPairStopped(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.startPair(os.Getenv("HOTCRAFT_FAST"), nil, "client")
	server, client := a.agree("client")
	syscall.Kill(server.num("pid"), syscall.SIGSTOP)
	replace(t, a.dir+"/proto.h", "int width;", "int width, height;")
	a.waitLog("server: a signal has stopped the program")
	for range 4 {
		for pid, state := range map[string]string{server["pid"]: "server · stopped by a signal", client["pid"]: "client · running"} {
			if out, err := a.hccArgs("status", "-pid", pid); err != nil || !strings.Contains(out, state) {
				t.Errorf("want %q: %v %s", state, err, out)
			}
		}
		time.Sleep(time.Second)
	}
	syscall.Kill(server.num("pid"), syscall.SIGCONT)
	a.waitLog("server: the old code stays until client has the change too")
	now, st := a.agree("client")
	a.went(server, now)
	a.went(client, st)
}

// Both have the old header in the file that doesn't compile with the new one, or
// wait for the program that does.
func TestPairOlderHeader(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.startPair(os.Getenv("HOTCRAFT_FAST"), nil, "client")
	stays := func(said string) {
		t.Helper()
		if !strings.Contains(said, "client: ") || !strings.Contains(said, "client.c") || !strings.Contains(said, "server: the old code stays until client has the change too") || strings.Contains(said, "✓") {
			t.Errorf("client.c doesn't compile: %s", said)
		}
		time.Sleep(100 * time.Millisecond)
		_, st := a.agree("client")
		a.want(st, "version", "1", "twice", "42")
	}
	stays(a.refusedBy("client: ", "proto.h", "int width;", "int wide;", "return 1;", "return 2;"))
	stays(a.refusedBy("client: ", "shared.c", "x * 2", "x * 3"))
	a.patched(a.edit("proto.h", "int wide;", "int width;", "return 2;", "return 1;"), "twice in server, client")
	_, st := a.agree("client")
	a.want(st, "version", "1", "twice", "63")
	a.patched(a.edit("client.c", "return view.width;", "return view.width + 1;"), "width in client")
}

// A restart without a build brings the changes too.
func TestPairAgain(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.startPair(os.Getenv("HOTCRAFT_FAST"), a.buildFlags(), "client")
	server, client := a.agree("client")
	builds, from := a.count("builds", "built"), len(a.snapshot(&a.log))
	a.edit("proto.h", "int width;", "int width, height;", "return 1;", "return 2;")
	a.waitLogFrom(from, "client: restarted")
	a.waitLogFrom(from, "✓ patched version in server")
	now, st := a.agree("client")
	a.want(st, "version", "2")
	a.went(server, now)
	if st["pid"] == client["pid"] {
		t.Errorf("the client didn't start again: %v", st)
	}

	from = len(a.snapshot(&a.log))
	a.edit("proto.h", "int version, n;", "int version, n, more;")
	a.waitLogFrom(from, "server: restarted")
	a.waitLogFrom(from, "client: restarted")
	again, st2 := a.agree("client")
	if again["pid"] == now["pid"] || st2["pid"] == st["pid"] {
		t.Errorf("they didn't start again: %v %v", again, st2)
	}
	a.want(st2, "version", "2")
	log := strings.Join(a.snapshot(&a.log)[from:], "\n")
	if strings.Index(log, "server: restarted") > strings.Index(log, "client: restarted") {
		t.Errorf("the client started first: %s", log)
	}
	a.patched(a.edit("shared.c", "x * 2", "x * 3"), "twice in server, client")
	if n := a.count("builds", "built") - builds; n != 0 {
		t.Errorf("%d builds", n)
	}
}

func TestPairBuild(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.env = []string{"HOTCRAFT_RESTART=build"}
	a.startPair(os.Getenv("HOTCRAFT_FAST"), a.buildFlags(), "client")
	server, client := a.agree("client")

	// The client starts again, and the server is patched when it does.
	builds, from := a.count("builds", "built"), len(a.snapshot(&a.log))
	a.edit("proto.h", "int width;", "int width, height;", "return 1;", "return 2;")
	a.waitLogFrom(from, "client: not patched, a restart is needed")
	a.waitLogFrom(from, "client: restarted")
	a.waitLogFrom(from, "✓ patched version in server")
	now, st := a.agree("client")
	a.want(st, "version", "2")
	a.went(server, now)
	if st["pid"] == client["pid"] {
		t.Errorf("the client didn't start again: %v", st)
	}
	if n := a.count("builds", "built") - builds; n != 1 {
		t.Errorf("%d builds", n)
	}

	// If the build fails, neither has the change.
	server, client = now, st
	a.touch("broken")
	from = len(a.snapshot(&a.log))
	a.edit("proto.h", "int width, height;", "int width, height, depth;", "return 2;", "return 3;")
	a.waitLogFrom(from, "client: the build failed (exit status 3); the program goes on with its old code")
	time.Sleep(100 * time.Millisecond)
	now, st = a.agree("client")
	a.want(st, "version", "2")
	a.went(server, now)
	a.went(client, st)
	os.Remove(filepath.Join(a.dir, "broken"))
	from = len(a.snapshot(&a.log))
	a.edit("proto.h", "return 3;", "return 4;")
	a.waitLogFrom(from, "client: restarted")
	a.waitLogFrom(from, "✓ patched version in server")
	now, st = a.agree("client")
	a.want(st, "version", "4")
	a.went(server, now)

	// Both need the new build, and there is one for both.
	builds, from = a.count("builds", "built"), len(a.snapshot(&a.log))
	a.edit("proto.h", "int version, n;", "int version, n, more;")
	a.waitLogFrom(from, "server: restarted")
	a.waitLogFrom(from, "client: restarted")
	again, st2 := a.agree("client")
	if again["pid"] == now["pid"] || st2["pid"] == st["pid"] {
		t.Errorf("they didn't start again: %v %v", again, st2)
	}
	if n := a.count("builds", "built") - builds; n != 1 {
		t.Errorf("%d builds", n)
	}
	log := a.snapshot(&a.log)[from:]
	if strings.Index(strings.Join(log, "\n"), "server: restarted") > strings.Index(strings.Join(log, "\n"), "client: restarted") {
		t.Errorf("the client started first: %s", strings.Join(log, "\n"))
	}
	a.patched(a.edit("shared.c", "x * 2", "x * 3"), "twice in server, client")

	// A save during the build that both wait for.
	a.touch("slow")
	from = len(a.snapshot(&a.log))
	a.edit("proto.h", "n, more;", "n, more, still;", "return 4;", "return 5;")
	time.Sleep(200 * time.Millisecond)
	a.edit("proto.h", "n, more, still;", "n, more, still, another;", "return 5;", "return 6;")
	a.waitLogFrom(from, "server: restarted")
	a.waitLogFrom(from, "client: restarted")
	_, st = a.agree("client")
	a.want(st, "version", "6")

	// Only the server needs a second build, and the client starts after it.
	from = len(a.snapshot(&a.log))
	a.edit("proto.h", "still, another;", "still, another, last;", "return 6;", "return 7;")
	time.Sleep(200 * time.Millisecond)
	a.edit("server.c", "answered++;", "answered += 2;")
	a.waitLogFrom(from, "server: restarted")
	a.waitLogFrom(from, "client: restarted")
	_, st = a.agree("client")
	a.want(st, "version", "7")
	if n := a.count("overlaps", "overlap"); n != 0 {
		t.Errorf("%d builds ran at the same time as another", n)
	}
}

func TestPairEnds(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.group = true
	a.startPair(os.Getenv("HOTCRAFT_FAST"), nil, "client", "second", "third")
	first := a.from("client").num("pid")
	from := len(a.snapshot(&a.log))
	syscall.Kill(first, syscall.SIGSEGV)
	a.waitLogFrom(from, "client: the program was stopped by segmentation fault")
	a.waitLogFrom(from, "client: ended with status 139; server, client 2 and client 3 go on")
	syscall.Kill(a.from("second").num("pid"), syscall.SIGUSR2)
	a.waitLogFrom(from, "client 2: ended with status 0; server and client 3 go on")
	a.patched(a.edit("shared.c", "x * 2", "x * 3"), "twice in server, client 3")
	a.agree("third")
	syscall.Kill(-a.cmd.Process.Pid, syscall.SIGINT)
	a.ends(139)
}

// What is saved while hcc is paused goes into both at once.
func TestPairPaused(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.startPair(os.Getenv("HOTCRAFT_FAST"), nil, "client", "second")
	server, client := a.agree("client")
	if out, err := a.hccArgs("pause", "-pid", client["pid"]); err != nil || strings.Count(out, "paused: saves wait") != 1 {
		t.Errorf("pause: %v %s", err, out)
	}
	from := len(a.snapshot(&a.log))
	a.change("shared.c", "x * 2", "x * 3")
	for _, n := range []string{"server", "client", "client 2"} {
		a.waitLogFrom(from, n+": waiting for hcc patch: shared.c")
	}
	a.change("proto.h", "return 1;", "return 2;")
	a.change("server.c", "answered++;", "answered += 2;")
	a.poll("3 files to wait", func() bool {
		out, _ := a.hccArgs("status", "-pid", server["pid"])
		return strings.Contains(out, "paused, 3 files changed")
	})
	server, st := a.agree("second")
	a.want(st, "version", "1", "twice", "42")
	a.want(server, "disagreed", "0")

	out, err := a.hcc("patch")
	if err != nil || strings.Count(out, "client: patched ") != 1 || !strings.Contains(out, "client 2: patched ") || !strings.Contains(out, "server: patched ") {
		t.Errorf("patch: %v %s", err, out)
	}
	if n := a.logged("✓ patched"); n != 1 {
		t.Errorf("%d patches", n)
	}
	_, st = a.agree("second")
	a.want(st, "version", "2", "twice", "63")
	time.Sleep(100 * time.Millisecond) // for messages that were on their way
	server = a.from("server")
	time.Sleep(100 * time.Millisecond)
	a.want(a.from("server"), "disagreed", server["disagreed"])
	a.says("patch", "server: nothing new since the last patch", "client: nothing new")

	// A mistake in one holds all, also with an order for another.
	a.change("client.c", "return view.width;", "return view.nothing;")
	a.change("shared.c", "x * 3", "x * 4")
	out, err = a.hccArgs("patch", "-pid", server["pid"])
	if err == nil || !strings.Contains(out, "client: compile error") || !strings.Contains(out, "server: the old code stays until") {
		t.Errorf("patch with a mistake: %v %s", err, out)
	}
	a.change("client.c", "return view.nothing;", "return view.width;")
	a.says("patch", "server: patched twice", "client: patched twice", "client 2: patched twice")

	// server.c changed before the clients refuse something: no reason to try again.
	a.change("server.c", "answered += 2;", "answered += 3;")
	a.says("patch", "server: patched answer")
	from = len(a.snapshot(&a.log))
	a.change("proto.h", " width;", " more, width;")
	a.says("resume", "every save is patched again")
	a.waitLogFrom(from, "client: not patched")
	time.Sleep(500 * time.Millisecond)
	if log := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Count(log, "client: not patched") != 1 {
		t.Errorf("want it once: %s", log)
	}
	a.edit("proto.h", " more, width;", " width;")
	from = len(a.snapshot(&a.log))
	a.says("pause", "paused")
	a.says("resume", "every save is patched again")
	a.waitLogFrom(from, "every save is patched again")
	a.patched(a.edit("shared.c", "x * 4", "x * 5"), "twice in server, client, client 2")
	a.went(client, a.from("client"))
	if log := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Count(log, "every save is patched again") != 1 {
		t.Errorf("want one line: %s", log)
	}
}

// The server's build fails because of a file that only the client has. The
// server tries again when that is fixed.
func TestPairMistakeInBuild(t *testing.T) {
	t.Parallel()
	for _, during := range []bool{true, false} {
		t.Run(fmt.Sprintf("fixed during a build=%v", during), func(t *testing.T) {
			t.Parallel()
			a := buildPair(t)
			a.env = []string{"HOTCRAFT_RESTART=build"}
			a.write("build.sh", strings.Replace(a.text("build.sh"), "-c client.c -o client.o\n", "-c client.c -o client.o || { echo failed >> failures; sleep 1; rmdir building; exit 1; }\n", 1))
			a.startPair(os.Getenv("HOTCRAFT_FAST"), a.buildFlags(), "client")
			a.touch("slow")
			from := len(a.snapshot(&a.log))
			a.edit("server.c", "static int answered,", "static long answered = 100000,")
			a.waitLogFrom(from, "building")
			replace(t, a.dir+"/client.c", "return view.width;", "return view.width")
			if during {
				a.poll("the mistake", func() bool { return a.count("failures", "failed") == 1 })
			} else {
				a.waitLogFrom(from, "server: the build failed")
				a.waitLogFrom(from, "client.c:")
			}
			replace(t, a.dir+"/client.c", "return view.width", "return view.width + 1;")
			a.waitLogFrom(from, "server: restarted")
			a.waitLogFrom(from, "✓ patched width in client")
			server, client := a.agree("client")
			a.want(client, "width", "81")
			if server.num("answered") < 100000 {
				t.Errorf("the server has its old code: %v", server)
			}
			builds := a.count("builds", "built")
			time.Sleep(time.Second)
			now, st := a.agree("client")
			a.went(server, now)
			a.went(client, st)
			if n := a.count("builds", "built"); n != builds {
				t.Errorf("%d builds, then %d", builds, n)
			}
		})
	}
}

// The server's build has the client's file as it was before the save, in an
// object file that is newer than the save.
func TestPairSaveDuringOthersBuild(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.env = []string{"HOTCRAFT_RESTART=build"}
	a.write("build.sh", strings.Replace(a.text("build.sh"), "-c client.c -o client.o\n", "-c client.c -o client.o\nif [ -e late ]; then touch compiling; while [ -e late ]; do sleep 0.05; done; touch client.o; fi\n", 1))
	a.startPair(os.Getenv("HOTCRAFT_FAST"), a.buildFlags(), "client")
	a.patched(a.edit("client.c", "return view.width;", "return view.width + 1;"), "width in client")
	a.touch("late")
	from := len(a.snapshot(&a.log))
	replace(t, a.dir+"/server.c", "static int answered,", "static long answered = 100000,")
	a.poll("the client's file to be compiled", func() bool { _, err := os.Stat(a.dir + "/compiling"); return err == nil })
	replace(t, a.dir+"/client.c", "return view.width + 1;", "return view.width + 2;")
	os.Remove(a.dir + "/late")
	a.waitLogFrom(from, "server: restarted")
	a.waitLogFrom(from, "✓ patched width in client")
	a.poll("the save", func() bool { return a.from("client")["width"] == "82" })
	from = len(a.snapshot(&a.log))
	if out, err := a.hccArgs("restart", "-pid", a.from("client")["pid"]); err != nil || !strings.Contains(out, "restarted") {
		t.Errorf("%v %s", err, out)
	}
	a.waitLogFrom(from, "client: restarted")
	_, client := a.agree("client")
	a.want(client, "width", "82")
}

// The server gets its patch after the client has started again, and hcc patch
// answers then.
func TestPairPausedBuild(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.startPair(os.Getenv("HOTCRAFT_FAST"), a.buildFlags(), "client")
	server, client := a.agree("client")
	for i, asked := range []string{"client", "server"} {
		a.says("pause", "paused")
		a.change("proto.h", " width;", " more"+itoa(i)+", width;", "return "+itoa(i+1)+";", "return "+itoa(i+2)+";")
		out, err := a.hccArgs("patch", "-pid", map[string]string{"client": client["pid"], "server": server["pid"]}[asked])
		if err != nil || !strings.Contains(out, "client: restarted") || !strings.Contains(out, "server: patched version") || strings.Contains(out, "old code stays") {
			t.Errorf("asked the %s: %v %s", asked, err, out)
		}
		now, st := a.agree("client")
		a.want(st, "version", itoa(i+2))
		a.went(server, now)
		server, client = now, st
		a.says("resume", "every save is patched again")
	}
}

// While the client's compile hangs, the server has to wait for it.
func TestPairStops(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.slowDown()
	a.startPair("off", nil, "client")
	a.waitLogNote("server: compiled every file once")
	a.waitLogNote("client: compiled every file once")
	a.hang("client.c")
	replace(t, a.dir+"/proto.h", "return 1;", "return 2;")
	pids := a.hung()
	replace(t, a.dir+"/proto.h", "return 2;", "return 3;")
	a.waitLog("✓ patched version in server, client")
	a.gone(pids)
	_, st := a.agree("client")
	a.want(st, "version", "3")
	if n := a.logged("✓ patched"); n != 1 {
		t.Errorf("%d patches", n)
	}
	a.hang("client.c")
	replace(t, a.dir+"/proto.h", "return 3;", "return 4;")
	a.stops(syscall.SIGTERM, 143)
}

// The settings file names both, and the header they share is generated once.
func TestPairSettings(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.put("proto.in", strings.Replace(a.text("proto.h"), "return 1;", "return VERSION;", 1))
	a.put("in.txt", "1")
	a.put("gen.sh", "echo ran >> generated; sed \"s/VERSION/$(cat in.txt)/\" proto.in > proto.h")
	b, _ := json.Marshal(settings{"program": "./server", "args": []string{a.dir}, "and": []string{"./client '" + a.dir + "' client"}, "compile_commands": ".", "generate": "sh gen.sh", "generate_from": []string{"in.txt"}})
	a.write("hotcraft.json", string(b))
	a.cwd = filepath.Join(a.dir, "folder")
	os.Mkdir(a.cwd, 0o755)
	a.begin(os.Getenv("HOTCRAFT_FAST"), "run", "-v")
	a.waitLog("server: watching")
	a.waitLog("client: watching")
	server, client := a.agree("client")
	ran := a.count("generated", "ran")
	replace(t, a.dir+"/in.txt", "1", "2")
	a.patched(a.waitLog("✓ patched"), "version in server, client")
	now, st := a.agree("client")
	a.want(st, "version", "2")
	a.went(server, now)
	a.went(client, st)
	if n := a.count("generated", "ran") - ran; n != 1 {
		t.Errorf("the generate command ran %d times", n)
	}
}

// Editors are told about each program by its name.
func TestPairWatched(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.startPair(os.Getenv("HOTCRAFT_FAST"), nil, "client")
	w := a.follow(a.dir)
	both := func(kind string) {
		t.Helper()
		one, two := w.next(kind).Program, w.next(kind).Program
		if one == two || one != "server" && two != "server" || one != "client" && two != "client" {
			t.Errorf("%s for %q and %q", kind, one, two)
		}
	}
	both("attached")
	a.patched(a.edit("shared.c", "x * 2", "x * 3"), "twice in server, client")
	both("patched")
	a.cmd.Process.Kill()
	both("exited")
}

// Both programs load the project's header, which hcc precompiles itself.
func TestPairPrecompiled(t *testing.T) {
	t.Parallel()
	a := scratch(t, headers)
	use := precompiled["cmake"].gcc
	if clang(t) {
		use = precompiled["cmake"].clang
	}
	a.made("build", flags+use[0],
		flags+use[1]+" -o main.o -c ../main.cpp",
		flags+use[1]+" -o util.o -c ../util.cpp",
		"CXX -g -o ../app main.o util.o")
	a.start("off", []string{"-and", "'" + a.dir + "/app'"})
	a.poll("two programs", func() bool { return len(a.pids()) == 2 })
	all := func(key, value string) {
		t.Helper()
		for _, pid := range a.pids() {
			a.want(a.of(itoa(pid)), key, value)
		}
	}
	all("util", "8")
	a.patched(a.edit("scale.hpp", "n * 2", "n * 3"), "scale(int) in app, app 2")
	all("util", "11")
	a.patched(a.edit("util.cpp", ".size();", ".size() + 10;"), "util(int) in app, app 2")
	all("util", "21")
	if said := a.edit("scale.hpp", "n * 3", "n * nothing"); strings.Count(said, "compile error") != 1 {
		t.Errorf("want one error: %s", said)
	}
	a.patched(a.edit("scale.hpp", "n * nothing", "n * 4"), "scale(int) in app, app 2")
	all("util", "24")
}

func TestPairNotFound(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.launch("off", []string{"-p", a.dir, "-and", a.dir + "/nothing"}, filepath.Join(a.dir, "server"), a.dir)
	a.ends(1)
	if out := a.snapshot(&a.out); len(out) > 0 {
		t.Errorf("the server was started: %v", out)
	}
}

// A program that can't be patched yet holds the others too.
func TestPairFrames(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "frames", framesOptions(t))
	os.Mkdir(filepath.Join(a.dir, "two"), 0o755)
	exe := filepath.Join(a.dir, "app")
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-and", "'" + exe + "' '" + a.dir + "/two'"}, exe, a.dir)
	_, one, _ := strings.Cut(a.waitLog("app: watching"), "pid ")
	_, two, _ := strings.Cut(a.waitLog("app 2: watching"), "pid ")
	a.patched(a.edit("main.cpp", "return 1;", "return 2;"), "first() in app, app 2")
	for _, pid := range []string{one, two} {
		a.want(a.of(pid), "first", "2", "torn", "0")
	}

	a.touch("two/pause")
	a.of(two)
	from := len(a.snapshot(&a.log))
	a.edit("main.cpp", "return 2;", "return 3;")
	a.waitLogFrom(from, "app 2: waiting for hotcraft_frame()")
	a.waitLogFrom(from, "app: the old code stays until app 2 has the change too")
	for _, pid := range []string{one, two} {
		a.want(a.of(pid), "first", "2", "torn", "0")
	}
	os.Remove(filepath.Join(a.dir, "two", "pause"))
	a.waitLogFrom(from, "✓ patched first() in app, app 2")
	for _, pid := range []string{one, two} {
		a.want(a.of(pid), "first", "3", "torn", "0")
	}
}

// Two hcc's in two terminals that work on the same files.
func TestTwoRuns(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	b := &app{t: t, dir: a.dir, done: make(chan error, 1)}
	a.touch("slow")
	mode := os.Getenv("HOTCRAFT_FAST")
	flags := append([]string{"-p", a.dir}, a.buildFlags()...)
	a.launch(mode, flags, filepath.Join(a.dir, "server"), a.dir)
	b.launch(mode, flags, filepath.Join(a.dir, "client"), a.dir)
	a.waitLog("watching")
	b.waitLog("watching")
	server, client := a.from("server"), b.from("client")

	a.edit("shared.c", "x * 2", "x * 3")
	b.waitLog("✓ patched twice")
	a.went(server, a.from("server"))
	a.went(client, b.from("client"))
	a.want(a.from("server"), "twice", "63")
	a.want(b.from("client"), "twice", "63")

	from, froms := len(a.snapshot(&a.log)), len(b.snapshot(&b.log))
	a.edit("proto.h", "int version, n;", "int version, n, more;", "return 1;", "return 2;")
	a.waitLogFrom(from, "● restarted")
	b.waitLogFrom(froms, "● restarted")
	a.want(a.from("server"), "version", "2", "twice", "63")
	a.want(b.from("client"), "version", "2", "twice", "63")
	if n := a.count("overlaps", "overlap"); n != 0 {
		t.Errorf("%d builds ran at the same time as another", n)
	}
	b.patched(b.edit("client.c", "return view.width;", "return view.width + 1;"), "width")
	if _, err := strconv.Atoi(b.from("client")["n"]); err != nil {
		t.Error(err)
	}
}

// A program that was built before the last changes is refused.
func TestStaleInstance(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.startPair(os.Getenv("HOTCRAFT_FAST"), nil, "client")
	a.patched(a.edit("shared.c", "x * 2", "x * 3"), "twice in server, client")
	b := &app{t: t, dir: a.dir, done: make(chan error, 1)}
	b.launch("off", []string{"-p", a.dir}, filepath.Join(a.dir, "client"), a.dir, "late")
	b.ends(1)
	if log := strings.Join(b.snapshot(&b.log), "\n"); !strings.Contains(log, "shared.c was changed after") {
		t.Errorf("it doesn't say why: %s", log)
	}
	a.agree("client")
}
