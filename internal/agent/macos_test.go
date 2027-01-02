package agent

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// macos runs macOS code of the agent with a made-up system below it.
func macos(t *testing.T, what string) []byte {
	t.Helper()
	text := string(agentC)
	common, rest, ok := strings.Cut(text, "// ---------------------------------------------------------------- macOS\n")
	from, to := strings.Index(rest, "static int unused, blank;"), strings.Index(rest, "static useconds_t longer(")
	if !ok || from < 0 || to < from {
		t.Fatal("agent.c looks different")
	}
	dir := t.TempDir()
	for name, text := range map[string]string{"common.c": common, "macos.c.part": rest[from:to]} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(dir, "a")
	args := []string{"-g", "-w", "-I", dir, "-o", exe, "testdata/macos.c"}
	if runtime.GOOS == "linux" { // on ARM, others can be at addresses that macOS doesn't have
		args = append(args, "-no-pie", "-fno-pie")
	}
	if b, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), args...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	out, err := exec.Command(exe, what).Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMacOSStacks(t *testing.T) {
	const loop, main, start, handled = 0x1100, 0x2200, 0x3300, 0x5528
	deep := []uint64{loop, start}
	for range 512 {
		deep = append(deep, main)
	}
	threads := []pause.Stack{
		{At: []uint64{loop, start, main, start}},
		{At: []uint64{loop, start, main}, Cut: true}, // on a stack that the program made
		{At: []uint64{loop, start, main}, Cut: true}, // its caller is on another stack
		{At: []uint64{loop, start}, Cut: true},       // a frame that can't be read
		{At: []uint64{loop, start, handled, main, start}, Cut: true},
		{At: []uint64{loop, start}}, // it begins just now
		{At: deep, Cut: true},
	}
	b := macos(t, "stacks")
	low, handler := le.Uint64(b), le.Uint64(b[8:])
	at := func(s pause.Stack, i int, sp uint64) pause.Stack {
		s.Thread, s.Ran, s.Lost, s.SP, s.Low = uint64(i)+1, 6, s.Cut, slices.Repeat([]uint64{sp}, len(s.At)), low
		return s
	}
	last := at(threads[0], 7, low+7*8)
	for i := range threads {
		threads[i] = at(threads[i], i, low+uint64(i)*8)
	}
	threads[1].Low = 0
	threads[4] = at(threads[4], 4, handler)
	threads[4].Low = 0
	want := slices.Concat(threads, []pause.Stack{last}, threads, []pause.Stack{{Cut: true, Lost: true}}, threads, []pause.Stack{{Cut: true, Lost: true}})
	got, err := new(Conn).stacks(b[16 : len(b)-16])
	if err != nil || len(got) != len(want) {
		t.Fatalf("%d threads, want %d, and %v", len(got), len(want), err)
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("%d: %+v, want %+v", i, got[i], want[i])
		}
	}
	if used := registers(b[len(b)-16:]); int64(used[0]) != -1 || used[1] != 1 {
		t.Errorf("it's in what to avoid: %v, want none, and unknown", used)
	}
}

// A library function that doesn't set the frame pointer, and what it called, lead to
// its caller only through the stack.
func TestMacOSHiddenCallers(t *testing.T) {
	const loop, start = 0x1100, 0x3300
	b := macos(t, "hides")
	for range 2 { // both kinds of tables
		at, caller, other, n := le.Uint64(b), le.Uint64(b[8:]), le.Uint64(b[16:]), 8*le.Uint64(b[24:])
		got, err := new(Conn).stacks(b[32 : 32+n])
		b = b[32+n:]
		want := [][]uint64{
			{at + 8, loop, caller, other, start},
			{at + 0x44, loop, start},
			{at + 0x88, loop, start},
			{loop, at + 12, caller, other, start},
			{loop, loop, at + 12, caller, other, start},
			{loop, caller, start},
		}
		if err != nil || len(got) != len(want) {
			t.Fatalf("%d threads, want %d, and %v", len(got), len(want), err)
		}
		for i := range want {
			if !slices.Equal(got[i].At, want[i]) || got[i].Cut {
				t.Errorf("%d: %#x, want %#x, cut %v", i, got[i].At, want[i], got[i].Cut)
			}
		}
	}
}

// A thread that has the frame pointer of the function where it goes on, but isn't there yet.
func TestMacOSSwitches(t *testing.T) {
	const want = "seen\nseen\ncan't tell\nseen\ncan't tell\n"
	if got := string(macos(t, "switches")); got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestMacOSCrowd(t *testing.T) {
	if got := string(macos(t, "crowds")); got != "0\n-4\n" {
		t.Error(got)
	}
}

func TestMacOSCopies(t *testing.T) {
	const no = "the stacks of the program's threads can't be read\n"
	if got := string(macos(t, "copies")); got != "copied\n"+no+no+"copied\n" {
		t.Error(got)
	}
}

func TestMacOSWrite(t *testing.T) {
	lines := strings.Split(strings.TrimSpace(string(macos(t, "writes"))), "\n")
	if lines[0] != "written" || len(lines) < 12 {
		t.Fatalf("%q", lines)
	}
	for i, l := range lines[1:] {
		once, always, _ := strings.Cut(l, ", ")
		if once != "as before" || always != "as before" && (always != "partly" || i < len(lines)-4) {
			t.Errorf("without call %d: %s; without all from there: %s", i+1, once, always)
		}
	}
}
