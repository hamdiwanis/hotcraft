package agent

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"testing"
	"time"
)

const sleeps = "#include <unistd.h>\nint main(void) { sleep(60); }\n"

// A program that restricts its own system calls may end with the next one that
// the agent makes, so it makes none by itself.
func TestAgentSleeps(t *testing.T) {
	c, _, _ := start(t, door(t), sleeps, nil)
	id, err := c.Thread()
	if err := errors.Join(err, c.HoldLoads()); err != nil {
		t.Fatal(err)
	}
	woken := func() string {
		time.Sleep(1500 * time.Millisecond)
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/status", c.PID, id))
		if err != nil {
			t.Fatal(err)
		}
		return regexp.MustCompile(`\nvoluntary\S*\s*\d+`).FindString(string(b))
	}
	if was, is := woken(), woken(); was != is || was == "" {
		t.Errorf("%q, and then %q", was, is)
	}
}
