package session

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

const rounds = `#include <stdio.h>
#include <unistd.h>

static void gate(void) { while (unlink("go")) unlink("waits"), usleep(1000); }
static void say(const char *s) { FILE *f = fopen("out", "a"); fprintf(f, "%s\n", s); fclose(f); }

static void play(void) {
	for (;;) {
		gate();
		say("play one");
	}
}

int main(int argc, char **argv) {
	int tick = 0;
	if (chdir(argv[1])) return 1;
	if (argc > 3) {
		for (;;) {
			int left = 1000;
			while (left--) {
				gate();
				say(left == 999 - tick++ ? "inner one" : "lost its place");
			}
		}
	}
	if (argc > 2) play();
	switch (argc) { // a table in the program, but not in patches
	case 11: return 1;
	case 12: return 2;
	case 13: return 3;
	case 14: return 4;
	case 15: return 5;
	case 16: return 6;
	}
	for (;;) {
		gate();
		say("main one");
	}
}
`

// game runs a program whose loop waits for each round.
type game struct {
	*Session
	t   *testing.T
	dir string
}

func startGame(t *testing.T, args ...string) *game {
	t.Helper()
	return startText(t, rounds, args...)
}

func startText(t *testing.T, text string, args ...string) *game {
	t.Helper()
	g := &game{t: t, dir: t.TempDir()}
	g.write("main.c", text)
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	exe := filepath.Join(g.dir, "app")
	for _, a := range [][]string{{"-g", "-c", "main.c", "-o", "main.o"}, {"main.o", "-o", exe}} {
		cmd := exec.Command(cc, a...)
		cmd.Dir = g.dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	db, err := json.Marshal([]map[string]string{{"directory": g.dir, "file": "main.c", "command": cc + " -g -c main.c -o main.o"}})
	if err != nil {
		t.Fatal(err)
	}
	g.write("compile_commands.json", string(db))
	if g.Session, err = Prepare(t.Context(), filepath.Join(g.dir, "compile_commands.json"), exe, Settings{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	g.Rebuilds = true
	if err := g.Start(t.Context(), append([]string{exe, g.dir}, args...)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		g.Cmd.Process.Kill()
		<-g.Done
	})
	return g
}

func (g *game) write(name, text string) {
	g.t.Helper()
	if err := os.WriteFile(filepath.Join(g.dir, name), []byte(text), 0o644); err != nil {
		g.t.Fatal(err)
	}
}

func (g *game) save(pairs ...string) *Result {
	g.t.Helper()
	g.write("main.c", strings.NewReplacer(pairs...).Replace(rounds))
	r, err := g.Patch(g.t.Context(), map[string]bool{filepath.Join(g.dir, "main.c"): true}, nil)
	if err != nil {
		g.t.Fatal(err)
	}
	return r
}

// round lets the program go on, and checks what it says. It's in the middle of
// a round before, and of the next one after that.
func (g *game) round(want string) {
	g.t.Helper()
	was, _ := os.ReadFile(filepath.Join(g.dir, "out"))
	g.write("go", "")
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if b, _ := os.ReadFile(filepath.Join(g.dir, "out")); len(b) > len(was) && b[len(b)-1] == '\n' {
			if got := strings.TrimSpace(string(b[len(was):])); got != want {
				g.t.Errorf("it says %q, want %q", got, want)
			}
			return
		}
	}
	g.t.Fatalf("the program doesn't go on: %s", g.stuck())
}

// waits returns once the program waits for the next round.
func (g *game) waits() {
	g.t.Helper()
	g.write("waits", "")
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if _, err := os.Stat(filepath.Join(g.dir, "waits")); err != nil {
			return
		}
	}
	g.t.Fatalf("the program doesn't wait: %s", g.stuck())
}

// stuck says all that helps to find out why a program stands still.
func (g *game) stuck() string {
	pid := strconv.Itoa(g.Cmd.Process.Pid)
	_, err := os.Stat(filepath.Join(g.dir, "go"))
	out, _ := os.ReadFile(filepath.Join(g.dir, "out"))
	s := fmt.Sprintf("it has seen the file: %v. It said:\n%s", err != nil, out)
	if c := g.Conn.Crashed(); c != nil {
		s += fmt.Sprintf("It crashed: %+v\n", *c)
	}
	for _, c := range [][]string{{"ps", "-o", "stat,time,command", "-p", pid}, {"sample", pid, "1", "-mayDie", "-file", "/dev/stdout"}} {
		if b, err := exec.Command(c[0], c[1:]...).CombinedOutput(); !errors.Is(err, exec.ErrNotFound) {
			s += string(b)
		}
	}
	return s
}

func (g *game) function(name string) *replaced {
	g.t.Helper()
	for _, f := range g.replaced {
		if f.name == symbol(name) {
			return f
		}
	}
	g.t.Fatalf("%s wasn't replaced", name)
	return nil
}

// put writes code as a debugger would.
func (g *game) put(code ...[2]uint64) {
	g.t.Helper()
	if _, err := g.Conn.Redirect(agent.Code{Back: code}, g.exe.prog.JumpSize, g.pauser, &g.fallback, nil); err != nil {
		g.t.Fatal(err)
	}
}

func breakpoint(code [2]uint64, jump uint64) [2]uint64 {
	b := binary.LittleEndian.AppendUint64(nil, code[1])
	if jump == 4 {
		copy(b, []byte{0, 0, 0x20, 0xd4})
	} else {
		b[0] = 0xcc
	}
	return [2]uint64{code[0], binary.LittleEndian.Uint64(b)}
}

// A jump over a debugger's breakpoint would get the byte that was there back
// into its middle.
func TestBreakpointInLoop(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{"main": nil, "play": {"play"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			one, two := name+" one", name+" two"
			g := startGame(t, args...)
			g.round(one)
			if r := g.save(one, two); r.Stays != "" {
				t.Fatalf("it stays: %v", r.Why)
			}
			g.round(one)
			g.round(two)
			code := g.function(name).old[0].way.was
			slide := g.Conn.Slide

			g = startGame(t, args...)
			g.round(one)
			g.waits() // not on its way through the breakpoints
			for i := range code {
				code[i][0] += g.Conn.Slide - slide
				g.put(breakpoint(code[i], g.exe.prog.JumpSize))
			}
			r := g.save(one, two)
			c := g.function(name).old[0]
			if !blocked(c.why) || c.way != nil || len(r.Moved) > 0 || (r.Stays != "") != (name == "main") || blocked(r.Why) != (name == "main") {
				t.Fatalf("%+v, and %v", r, c.why)
			}
			for end := time.Now().Add(soon + forLong + time.Second); name != "main" && time.Now().Before(end); time.Sleep(LookEvery) {
				if o := g.Look(); len(o.Loops) > 0 {
					t.Fatalf("a restart because of %v", o.Loops)
				}
			}
			g.put(code...)
			g.round(one)
			if r := g.save(one, two); r.Stays != "" || c.why != nil || c.way == nil {
				t.Fatalf("saved again: %+v, and %v", r, c.why)
			}
			g.round(one)
			g.round(two)
			if o := g.Look(); !slices.Equal(o.Moved, []string{name}) {
				t.Errorf("%+v", o)
			}
		})
	}
}

// A breakpoint may come between the look at the code and the jump.
func TestCodeChangedMeanwhile(t *testing.T) {
	t.Parallel()
	g := startGame(t)
	at := g.main()
	read := func() [2]uint64 {
		b, err := g.Conn.Read(at, 7)
		if err != nil {
			t.Fatal(err)
		}
		return [2]uint64{at, word(b)}
	}
	was := read()
	for _, p := range []pause.Pauser{g.pauser, nil} {
		_, err := g.Conn.Redirect(agent.Code{Jumps: [][2]uint64{{at, g.Conn.FirstPool}}, Was: [][2]uint64{breakpoint(was, g.exe.prog.JumpSize)}}, g.exe.prog.JumpSize, p, &g.fallback, nil)
		if err == nil || !strings.Contains(err.Error(), "the code changed meanwhile") || read() != was {
			t.Errorf("%v, and the code went from %x to %x", err, was, read())
		}
	}
	g.round("main one")
}

// rearranges reports whether hcc can move the variables of a running call.
func rearranges(t *testing.T) bool {
	t.Helper()
	clang, err := (&Session{}).isClang(t.Context(), &compdb.Entry{Source: "a.c", Args: []string{cmp.Or(os.Getenv("CC"), "cc")}})
	if err != nil {
		t.Fatal(err)
	}
	return runtime.GOARCH != "arm64" || !clang
}

// The new variable comes before one that is in use, so that every compiler
// gives that another place. What the running loop needs is compiled for it
// before the save is live.
func TestVariablesStay(t *testing.T) {
	t.Parallel()
	g := startGame(t, "2", "3")
	g.round("inner one")
	edit := []string{"\t\t\tint left = 1000;\n", "\t\t\tint more[40];\n\t\t\tint left = 1000;\n",
		"tick++ ? \"inner one\"", "(more[1] = tick++) ? \"inner two\""}
	if !rearranges(t) {
		g.write("main.c", strings.NewReplacer(edit...).Replace(rounds))
		_, err := g.Patch(t.Context(), map[string]bool{filepath.Join(g.dir, "main.c"): true}, nil)
		if err == nil || !strings.Contains(err.Error(), "main runs until the program ends, and can't go on in its new code") {
			t.Fatalf("not refused: %v", err)
		}
		g.round("inner one")
		if r := g.save("inner one", "inner three"); r.Stays != "" {
			t.Fatalf("it stays: %v", r.Why)
		}
		g.round("inner one")
		g.round("inner three")
		return
	}
	r := g.save(edit...)
	if r.Stays != "" {
		t.Fatalf("it stays: %v", r.Why)
	}
	g.round("inner one")
	g.round("inner two")
	g.round("inner two")
	if f := g.function("main"); f.old[0].way == nil || f.old[0].way.to == f.live {
		t.Error("the new code was used as it is, which doesn't test anything")
	}
}

// The program's own copy is used again. The jump in its loop has to go, or it
// would lead back to the code that was given up.
func TestBackToOldCode(t *testing.T) {
	t.Parallel()
	g := startGame(t)
	at := g.main()
	if r := g.save("main one", "main two"); r.Stays != "" {
		t.Fatalf("it stays: %v", r.Why)
	}
	g.round("main one")
	g.round("main two")

	f := g.function("main")
	own, jumps := f.old[0].body, f.old[0].way.is
	again := []link.Redirect{{At: at, Size: own.to - at, Name: f.name}}
	g.prepare(g.exe, &link.Patch{Originals: again}, nil)
	if f.next != own {
		t.Fatalf("%+v isn't the program's own copy", f.next)
	}
	if _, err := g.compileLoose(own, own.of.built, f.name); err == nil {
		t.Error("another version was taken for it")
	}
	g.write("main.c", rounds)
	now, errs := g.compile(g.units)
	if errs[0] != nil {
		t.Fatal(errs[0])
	}
	g.exe.parts[g.units[0].Source].next = now[0]
	g.put(breakpoint(jumps[0], g.exe.prog.JumpSize))
	if _, err := g.jump(nil, again, nil); !blocked(err) {
		t.Errorf("with a breakpoint: %v", err)
	}
	if g.exe.prog.JumpSize == 5 {
		is := jumps[0]
		jumps[0][1] = word([]byte{0xe9, 0xcc, 0xcc, 0xcc, 0x3f})
		g.put(jumps[0])
		if _, _, err := g.undo(again, true); !blocked(err) {
			t.Errorf("with one that can't be seen: %v", err)
		}
		jumps[0] = is
	}
	g.put(jumps[0])
	if _, err := g.jump(nil, again, nil); err != nil {
		t.Fatal(err)
	}
	g.replace(again[0], false)
	g.exe.prog.DataAt = (g.exe.prog.DataAt + 1<<16) &^ (1<<16 - 1) // nothing was written there yet
	r := &Result{}
	if g.moveLoops(r, again); r.Stays != "" {
		t.Fatalf("it stays: %v", r.Why)
	}
	g.round("main two")
	g.round("main one")
	g.round("main one")

	if r := g.save("main one", "main three"); r.Stays != "" {
		t.Fatalf("it stays: %v", r.Why)
	}
	g.round("main one")
	g.round("main three")
}
