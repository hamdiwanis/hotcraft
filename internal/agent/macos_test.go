package agent

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
	from, to := strings.Index(rest, "// next_area goes on"), strings.Index(rest, "static int use_signal(")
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
	if b, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), "-g", "-w", "-I", dir, "-o", exe, "testdata/macos.c").CombinedOutput(); err != nil {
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
	for i := range threads {
		threads[i].Thread, threads[i].Ran, threads[i].Lost = uint64(i)+1, 7, threads[i].Cut
	}
	last := threads[0]
	last.Thread = 8
	want := slices.Concat(threads, []pause.Stack{last}, threads, []pause.Stack{{Cut: true, Lost: true}}, threads, []pause.Stack{{Cut: true, Lost: true}})
	b := macos(t, "stacks")
	got, err := stacks(b[:len(b)-16])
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

func TestMacOSCopies(t *testing.T) {
	const no = "the stacks of the program's threads can't be read\n"
	if got := string(macos(t, "copies")); got != "copied\n"+no+no {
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
