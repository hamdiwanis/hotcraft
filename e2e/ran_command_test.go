package e2e

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
)

// asked is an hcc ran in another terminal.
type asked struct {
	a          *app
	cmd        *exec.Cmd
	in         io.WriteCloser
	out        strings.Builder
	said       *bufio.Reader
	transcript string
}

// ran starts hcc ran, and returns when it wants the program to be used.
func (a *app) ran(args ...string) *asked {
	a.t.Helper()
	r := &asked{a: a, cmd: exec.Command(bin, append([]string{"ran", "-pid", itoa(a.cmd.Process.Pid)}, args...)...)}
	r.cmd.Dir, r.cmd.Env = a.dir, append(append(os.Environ(), "VISUAL=", "EDITOR=echo opened"), a.env...)
	r.cmd.Stdout = &r.out
	r.in, _ = r.cmd.StdinPipe()
	stderr, _ := r.cmd.StderrPipe()
	r.said = bufio.NewReader(stderr)
	if err := r.cmd.Start(); err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(func() { r.cmd.Process.Kill() })
	r.wait("now use the program")
	return r
}

func (r *asked) wait(text string) {
	r.a.t.Helper()
	for !strings.Contains(r.transcript, text) {
		l, err := r.said.ReadString('\n')
		r.transcript += l
		if err != nil {
			r.a.t.Fatalf("hcc ran didn't say %q: %s", text, r.transcript)
		}
	}
}

// ends returns the list, and what else hcc ran said.
func (r *asked) ends(typed string) (list, said string) {
	r.a.t.Helper()
	io.WriteString(r.in, typed)
	r.in.Close()
	rest, _ := io.ReadAll(r.said)
	r.cmd.Wait()
	return r.out.String(), r.transcript + string(rest)
}

// listed is what hcc ran prints for a press.
func (a *app) listed(jump string) string {
	text := ""
	for _, l := range a.pressed(jump) {
		i := strings.LastIndex(l, " ")
		l, n := l[:i], l[i+1:]
		i = strings.LastIndex(l, " ")
		text += l[i+1:] + ": " + l[:i]
		if n != "1" {
			text += " ×" + n
		}
		text += "\n"
	}
	return text
}

// button presses the button of the program "ran" under hcc.
func (a *app) button() state {
	a.t.Helper()
	st := a.next()
	n := st.num("pressed") + 1
	syscall.Kill(st.num("pid"), syscall.SIGUSR1)
	a.poll("the button", func() bool { return a.next().num("pressed") == n })
	return a.next()
}

func TestRanCommand(t *testing.T) {
	t.Parallel()
	a := build(t, "ran")
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"})
	found, _ := filepath.Glob(filepath.Join(os.TempDir(), "hotcraft-"+itoa(a.cmd.Process.Pid)+"-*"))
	if len(found) != 1 {
		t.Fatal(found)
	}
	events := follow(t, filepath.Join(found[0], "control"))

	r := a.ran()
	a.button()
	list, said := r.ends("\n")
	if want := a.listed("1"); list != want {
		t.Errorf("got\n%swant\n%s\n%s", list, want, said)
	}
	if !strings.Contains(said, "that run all the time") {
		t.Errorf("it doesn't say what it left out: %s", said)
	}
	if e := events(); e.Version != 1 || e.Time == "" || len(e.Ran) != strings.Count(list, "\n") || e.Ran[0].Count != 1 || !strings.HasPrefix(e.Ran[0].File, a.dir) {
		t.Errorf("event %+v", e)
	}

	// An editor asks without hcc ran.
	all := control.Sessions()
	hcc := all[slices.IndexFunc(all, func(s control.Session) bool { return s.PID == a.cmd.Process.Pid })]
	var turn struct{ ID int }
	if err := hcc.Call("ran-start", nil, &turn, wait()); err != nil || turn.ID != 2 {
		t.Errorf("ran-start: %+v %v", turn, err)
	}
	a.button()
	var got control.Event
	if err := hcc.Call("ran-stop", map[string]any{"id": turn.ID}, &got, wait()); err != nil {
		t.Error(err)
	}
	if e := events(); len(got.Ran) == 0 || !reflect.DeepEqual(got, e) {
		t.Errorf("answer %+v, event %+v", got, e)
	}

	// Pick one, and see nothing run.
	r = a.ran("-edit")
	a.button()
	list, said = r.ends("\n1\n")
	if lines := strings.Split(list, "\n"); !strings.HasPrefix(list, "  1  game.h:") || !strings.HasPrefix(lines[len(lines)-2], "opened +") || !strings.HasSuffix(list, a.dir+"/game.h\n") {
		t.Errorf("got\n%s\n%s", list, said)
	}
	if list, said = a.ran("-seconds", "0.2").ends(""); list != "" || !strings.Contains(said, "nothing ran but the ") {
		t.Errorf("without the button: %s\n%s", list, said)
	}

	// A save in the middle.
	r = a.ran()
	a.button()
	want := a.listed("1")
	a.patched(a.edit("rules.cpp", "height > 1.5f ? 10 : 1", "height > 1.5f ? 50 : 1"), "bonus(float)")
	st := a.button()
	if list, said = r.ends("\n"); list != want || !strings.Contains(said, "a save ended it early") {
		t.Errorf("got\n%swant\n%s\n%s", list, want, said)
	}
	for e := events(); !strings.Contains(e.Unsure, "a save ended it early"); e = events() {
		if e.Unsure != "" {
			t.Errorf("event %+v", e)
		}
	}
	a.want(st, "points", "90")

	// A second one takes over, and a new program has to be asked again.
	first := a.ran()
	r = a.ran()
	if _, said = first.ends("\n"); !strings.Contains(said, "taken over") {
		t.Errorf("the first one: %s", said)
	}
	a.restart()
	if _, said = r.ends("\n"); !strings.Contains(said, "it was started again meanwhile") {
		t.Errorf("after a restart: %s", said)
	}

	old := st["pid"]
	a.poll("the new program", func() bool { st = a.next(); return st["pid"] != old })
	from := len(a.snapshot(&a.log))
	syscall.Kill(st.num("pid"), syscall.SIGSEGV)
	a.waitLogFrom(from, "the program crashed")
	if out, err := a.hcc("ran"); err == nil || !strings.Contains(out, "the program isn't running") {
		t.Errorf("without a program: %v %s", err, out)
	}
}

// follow returns a function that waits for the next event of what ran.
func follow(t *testing.T, socket string) func() control.Event {
	t.Helper()
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	io.WriteString(c, "{\"cmd\":\"watch\"}\n")
	in := bufio.NewScanner(c)
	return func() control.Event {
		t.Helper()
		c.SetReadDeadline(time.Now().Add(wait()))
		for in.Scan() {
			if e := (control.Event{}); json.Unmarshal(in.Bytes(), &e) == nil && e.Event == "ran" {
				return e
			}
		}
		t.Fatalf("no event: %v", in.Err())
		return control.Event{}
	}
}

// TestRanKilled kills hotcraft while it watches. The program goes on.
func TestRanKilled(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "ran")
	pid := a.next().num("pid")
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
	a.ran()
	a.button()
	a.cmd.Process.Kill()
	a.cmd.Process.Wait()
	a.want(a.button(), "result", "2000"+pressResult, "points", "20", "lives", "3", "pid", itoa(pid))
}

// TestRanCarried watches a destructor that must leave an object alone, because
// a patch with a new layout has left it behind.
func TestRanCarried(t *testing.T) {
	t.Parallel()
	a, first := startCarry(t)
	if a.unseen(first) {
		return
	}
	a.patched(a.edit("carry.h", "// NEW", "// NEW\n\tint hats[3] = {4, 5, 6};"), "round(int)", "*")
	a.ran()
	a.touch("quit")
	a.ends(0)
	if out := strings.Join(a.snapshot(&a.out), "\n"); strings.Contains(out, "destroyed") {
		t.Error("the program destroyed the object that it had left behind")
	}
}
