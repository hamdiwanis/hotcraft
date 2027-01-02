package pause

import (
	"errors"
	"os"
	"testing"
	"time"
)

const thrower = `
#include <stdio.h>
static volatile int one = 1, out;
__attribute__((noinline)) static void fails(int x) { throw x; }
extern "C" __attribute__((noinline)) void outer() {
	for (;;) {
		try {
			fails(one);
		} catch (int e) {
			out = e;
		}
	}
}
int main() {
	printf("%p\n", (void *)outer);
	fflush(stdout);
	outer();
}
`

// A thread that throws all the time never looks as if it had left the function that
// catches.
func TestThrowingThread(t *testing.T) {
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	t.Setenv("CC", cxx)
	for name, flags := range map[string][]string{"shared": nil, "in the program": {"-static-libgcc"}} {
		t.Run(name, func(t *testing.T) {
			p, at := startC(t, thrower, append(flags, "-x", "c++"))
			var code []Code
			var all [][2]uint64
			for _, n := range []string{"outer", "outer.cold"} { // gcc may have put the catch elsewhere
				if c, ok := at[n]; ok {
					code, all = append(code, c), append(all, [2]uint64{c.From, c.To})
				}
			}
			checks := map[string]func() error{
				"tables": func() error { return p.Outside(code, time.Time{}) },
				"frames": func() error {
					if n, _ := p.Active(all, nil, all, nil, 0, 0); n < 0 {
						return nil
					}
					return &InUse{code[0]}
				},
			}
			for name, check := range checks {
				looks, missed := 0, 0
				for end := time.Now().Add(3 * time.Second); time.Now().Before(end); looks++ {
					_, err := p.Do(nil, check)
					if errors.Is(err, ErrUnavailable) {
						t.Skip(err)
					}
					if err == nil {
						missed++
					} else if !errors.As(err, new(*InUse)) {
						t.Fatal(err)
					}
				}
				if t.Logf("%s: %d looks", name, looks); missed > 0 {
					t.Errorf("%s: in %d of %d looks, it seemed to have left", name, missed, looks)
				}
			}
		})
	}
}
