package winproc

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/wincc"
)

// It needs no headers and no C library, and shows nothing.
const waiting = `
extern "C" __declspec(dllimport) void Sleep(unsigned long);
extern "C" __declspec(dllimport) void *CreateThread(void *, unsigned long long, unsigned long (*)(void *), void *, unsigned long, unsigned long *);
extern "C" int _fltused = 0;
volatile int counted, asked, answered;
int third(int n) { volatile char room[3000]; room[n & 7] = 1; for (;;) { Sleep(1); counted = counted + room[n & 7]; } }
int second(int n) { volatile int a = n; return third(a) + a; }
int first(int n) { return second(n + 1) + 1; }
unsigned long other(void *p) { return first(7); }
unsigned long busy(void *p) { for (volatile unsigned n = 0;; n = n + 1) { } }
extern "C" int answer(int n) { asked = asked + 1; return n + 40; }
extern "C" int main() {
	CreateThread(0, 0, other, 0, 0, 0);
	CreateThread(0, 0, busy, 0, 0, 0);
	return first(3);
}
`

// begin starts a program that was made of a source, and returns it with what is in it, where that
// is now.
func begin(t *testing.T, compile wincc.Compile, source string) (*Process, *image.Image, uint64) {
	t.Helper()
	exe := wincc.Link(t, compile("a.cpp", source), "kernel32.lib")
	cmd := exec.Command(exe)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	p, err := Open(uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		list, err := p.Modules()
		if err == nil && len(list) > 2 {
			if !strings.EqualFold(filepath.Base(list[0].Path), filepath.Base(exe)) {
				t.Errorf("the first module is %s", list[0].Path)
			}
			return p, im, list[0].Base - im.Base()
		} else if time.Now().After(end) {
			t.Fatal("the program doesn't begin: ", err)
		}
	}
}

func TestProcess(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile wincc.Compile) {
		p, im, slide := begin(t, compile, waiting)
		at := func(name string) image.Sym {
			s, ok := im.Globals[name]
			if !ok {
				t.Fatalf("no %s", name)
			}
			s.Addr += slide
			return s
		}
		number := func(name string) uint32 {
			b, err := p.Read(at(name).Addr, 4)
			if err != nil {
				t.Fatal(err)
			}
			return le.Uint32(b)
		}
		time.Sleep(50 * time.Millisecond)

		// where the threads are
		names := func(s Stack) string {
			var out []string
			for _, c := range s.Calls {
				for n, y := range im.Globals {
					if y.Func && c.PC-slide-y.Addr < y.Size {
						n, _, _ = strings.Cut(strings.TrimPrefix(n, "?"), "@")
						out = append(out, n)
					}
				}
			}
			return strings.Join(out, " ")
		}
		var seen []string
		stood, err := p.Do(0, nil, func(stacks []Stack) error {
			for _, s := range stacks {
				if n := names(s); n != "" {
					seen = append(seen, n)
					if s.Cut {
						t.Errorf("the calls of %s aren't known to the end: %x", n, s.Calls)
					}
				}
			}
			before := number("?counted@@3HC")
			time.Sleep(30 * time.Millisecond)
			if number("?counted@@3HC") != before {
				t.Error("the program went on")
			}
			return nil
		})
		slices.Sort(seen)
		if want := []string{"busy", "third second first main", "third second first other"}; err != nil || !slices.Equal(seen, want) {
			t.Errorf("the threads are in %q, want %q, %v", seen, want, err)
		}
		t.Logf("with 30 ms of waiting it stood still for %v", stood)
		before := number("?counted@@3HC")
		time.Sleep(50 * time.Millisecond)
		if number("?counted@@3HC") == before {
			t.Error("the program didn't go on")
		}

		// a function of the program, run for hcc
		if n, err := p.Call(true, 5*time.Second, at("answer").Addr, 2); n&0xffffffff != 42 || err != nil || number("?asked@@3HC") != 1 {
			t.Errorf("the function returned %d, %v, and was called %d times", n, err, number("?asked@@3HC"))
		}

		// what libraries have
		libs, err := p.Libraries()
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"Sleep", "RtlAddFunctionTable", "HeapAlloc"} { // the last one is in ntdll, as another function
			if to, err := libs.Find(name); to == 0 || err != nil {
				t.Errorf("%s is at %#x, %v", name, to, err)
			}
		}
		if to, err := libs.Find("NoSuchFunction"); to != 0 || err != nil {
			t.Errorf("a function that nothing has: %#x, %v", to, err)
		}

		// memory near the program
		from := im.Base() + slide
		room, err := p.Room(from, from+1<<31, 1<<20, 1<<16)
		if err != nil || room < from || room+1<<20+1<<16 > from+1<<31 {
			t.Fatalf("new memory at %#x for a program at %#x, %v", room, from, err)
		}
		if err := p.Write(room+4, []byte{1, 2, 3}); err != nil {
			t.Error(err)
		}
		if b, err := p.Read(room, 8); err != nil || string(b) != "\x00\x00\x00\x00\x01\x02\x03\x00" {
			t.Errorf("the new memory has %x, %v", b, err)
		}
		if _, err := p.Room(from, from+1<<12, 1<<20, 0); err == nil {
			t.Error("there was room where the program is")
		}

		// a jump in the middle of a loop that always runs
		if _, err := p.Redirect(20*time.Millisecond, []Jump{{at("?busy@@YAKPEAX@Z").Addr, from + 1<<40}}); err == nil {
			t.Error("a jump went farther than it can")
		}
	})
}
