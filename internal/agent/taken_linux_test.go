package agent

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// Forks need new memory at the same address as the program.
func TestTaken(t *testing.T) {
	c := connect(t, "int getchar(void); int main(void) { return getchar(); }")
	from, to := c.Exe, c.Exe+1<<16
	first, err := c.NewPool(from, to, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sleep", "100")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	other := &fork{Conn: &Conn{}}
	other.PID = uint64(cmd.Process.Pid)
	f := &Forks{all: map[*fork]bool{other: true}}
	got := f.taken(0, 1<<48)
	for end := time.Now().Add(10 * time.Second); len(got) < 3 && time.Now().Before(end); time.Sleep(time.Millisecond) {
		got = f.taken(0, 1<<48) // it may only just have begun
	}
	if len(got) < 3 {
		t.Errorf("the memory of %s: %x", pause.Proc(cmd.Process.Pid, "maps"), got)
	}
	if got := f.taken(1<<40, 1<<40); len(got) > 0 {
		t.Errorf("near nothing: %x", got)
	}

	taken := [][2]uint64{{first - 40<<20, first}, {first + 1<<20, first + 2<<20}}
	ask := le.AppendUint64(le.AppendUint64(le.AppendUint64(nil, from), to), 1<<20)
	for _, r := range taken {
		ask = le.AppendUint64(le.AppendUint64(ask, r[0]), r[1])
	}
	at, err := c.number(opPool, ask)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range taken {
		if at < r[1] && r[0] < at+1<<20 {
			t.Errorf("%#x is what another process has: %x", at, r)
		}
	}
	if err := c.Write(at, []byte(strings.Repeat("x", 16)), true); err != nil {
		t.Error(err)
	}
}
