package pause

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

const counters = 8

func TestMain(m *testing.M) {
	if f := os.Getenv("PAUSE_TEST_CHILD"); f != "" {
		child(f)
	}
	if pid, _ := strconv.Atoi(os.Getenv("PAUSE_TEST_STOP")); pid != 0 {
		_, err := New(pid, 0).Do(never, func() error {
			fmt.Println("stopped")
			select {}
		})
		fmt.Println(err)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func shared(name string) (*[counters + 1]atomic.Uint64, error) {
	f, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := syscall.Mmap(int(f.Fd()), 0, 4096, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return nil, err
	}
	return (*[counters + 1]atomic.Uint64)(unsafe.Pointer(&b[0])), nil
}

// child counts on 8 threads while others start and end, until it is told
// to exit.
func child(name string) {
	c, err := shared(name)
	if err != nil {
		os.Exit(1)
	}
	if os.Getenv("PAUSE_TEST_WAITS") != "" {
		waiting(c)
	}
	for i := range counters {
		go func() {
			runtime.LockOSThread()
			for {
				for range 1000 {
					c[i].Add(1)
				}
				time.Sleep(10 * time.Microsecond)
			}
		}()
	}
	go func() {
		for {
			done := make(chan bool)
			go func() {
				runtime.LockOSThread() // the thread ends with the goroutine
				close(done)
			}()
			<-done
		}
	}()
	go func() {
		runtime.LockOSThread()
		sleeper(c)
	}()
	life, _ := strconv.Atoi(os.Getenv("PAUSE_TEST_LIFE"))
	for c[0].Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(time.Duration(life) * time.Millisecond)
	os.Exit(7)
}

// waiting counts the system calls that return too early.
func waiting(c *[counters + 1]atomic.Uint64) {
	long := unsafe.Pointer(&syscall.Timespec{Sec: 1000})
	ep, _ := syscall.EpollCreate1(0)
	var event syscall.EpollEvent
	pair, _ := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	syscall.SetsockoptTimeval(pair[0], syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Sec: 1000})
	usr2 := uint64(1) << (syscall.SIGUSR2 - 1)
	sem, _, _ := syscall.Syscall(syscall.SYS_SEMGET, 0, 1, 0o600)
	op := [3]int16{0, -1, 0}
	var b [1]byte
	for i, call := range [][]uintptr{
		{syscall.SYS_EPOLL_PWAIT, uintptr(ep), uintptr(unsafe.Pointer(&event)), 1, 1000000, 0, 0},
		{syscall.SYS_RECVFROM, uintptr(pair[0]), uintptr(unsafe.Pointer(&b)), 1, 0, 0, 0},
		{syscall.SYS_RT_SIGTIMEDWAIT, uintptr(unsafe.Pointer(&usr2)), 0, uintptr(long), 8, 0, 0},
		{syscall.SYS_SEMTIMEDOP, sem, uintptr(unsafe.Pointer(&op)), 1, uintptr(long), 0, 0},
		{syscall.SYS_NANOSLEEP, uintptr(long), 0, 0, 0, 0, 0},
	} {
		go func() {
			runtime.LockOSThread()
			for {
				syscall.Syscall6(call[0], call[1], call[2], call[3], call[4], call[5], call[6])
				c[i].Add(1)
			}
		}()
	}
	time.Sleep(200 * time.Millisecond)
	c[counters].Store(uint64(uint32(sem)) + 1) // the first one has number 0
	time.Sleep(time.Hour)
}

// sleeper waits in the kernel, below two functions of its own.
//
//go:noinline
func sleeper(c *[counters + 1]atomic.Uint64) {
	c[counters].Store(uint64(reflect.ValueOf(sleeper).Pointer()))
	inner()
}

//go:noinline
func inner() {
	for {
		ts := syscall.Timespec{Sec: 1000}
		syscall.Syscall(syscall.SYS_NANOSLEEP, uintptr(unsafe.Pointer(&ts)), 0, 0)
	}
}

// TestStacks looks for a function that is waiting for one it called.
func TestStacks(t *testing.T) {
	cmd, c, p := startChild(t, int((12 * patience()).Milliseconds()))
	defer p.Close()
	defer Wait(cmd)
	defer cmd.Process.Kill()
	for c[counters].Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(patience() / 250)
	fn := c[counters].Load()
	for i := range 50 {
		stacks, err := p.Stacks(nil)
		if errors.Is(err, ErrUnavailable) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		in := 0
		for _, s := range stacks {
			if slices.ContainsFunc(s.At, func(pc uint64) bool { return pc > fn && pc < fn+128 }) {
				in++
			}
		}
		if in != 1 {
			t.Fatalf("look %d: %d threads in sleeper at %#x: %+v", i, in, fn, stacks)
		}
	}
}

// TestReturns finds code that a thread goes back to only later, as from a signal
// handler.
func TestReturns(t *testing.T) {
	cmd, c, p := startChild(t, int((12 * patience()).Milliseconds()))
	defer p.Close()
	defer Wait(cmd)
	defer cmd.Process.Kill()
	for c[counters].Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(patience() / 250)
	fn := c[counters].Load()
	ran := false
	f := func() error { ran = true; return nil }
	back := func(pc, _ uint64) bool { return pc > fn && pc < fn+128 }
	if _, err := p.Do(func(pc, at uint64) bool { return at == 0 && back(pc, at) }, f); errors.Is(err, ErrUnavailable) {
		t.Skip(err)
	} else if err != nil || !ran {
		t.Fatalf("no thread is there now, but: %v", err)
	}
	ran = false
	if _, err := p.Do(back, f); err == nil || ran {
		t.Errorf("a thread goes back there, but nothing was in the way (%v)", err)
	}
	if _, err := p.Do(never, f); err != nil || !ran {
		t.Errorf("nothing is in the way, but: %v", err)
	}
}

func startChild(t *testing.T, life int) (*exec.Cmd, *[counters + 1]atomic.Uint64, Pauser) {
	t.Helper()
	name := filepath.Join(t.TempDir(), "shared")
	if err := os.WriteFile(name, make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := shared(name)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "PAUSE_TEST_CHILD="+name, "PAUSE_TEST_LIFE="+strconv.Itoa(life))
	if os.Getenv("PAUSE_TEST_WAITS") != "" {
		cmd.Env = append(cmd.Env, "GODEBUG=asyncpreemptoff=1") // Go's own signals also end a waiting call early
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := New(cmd.Process.Pid, 0)
	if p == nil {
		t.Fatal("no pidfd_open")
	}
	for c[0].Load()+c[counters].Load() == 0 && !ended(cmd.Process.Pid, cmd.Process.Pid) {
		time.Sleep(time.Millisecond)
	}
	return cmd, c, p
}

// TestWaits checks that system calls go on waiting after a pause.
func TestWaits(t *testing.T) {
	t.Setenv("PAUSE_TEST_WAITS", "1")
	cmd, c, p := startChild(t, 0)
	defer p.Close()
	defer Wait(cmd)
	defer cmd.Process.Kill()
	defer func() { syscall.Syscall(syscall.SYS_SEMCTL, uintptr(c[counters].Load()-1), 0, 0) }()
	for range 50 {
		if _, err := p.Do(never, func() error { return nil }); errors.Is(err, ErrUnavailable) {
			t.Skip(err)
		} else if err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	early(t, c)
}

func early(t *testing.T, c *[counters + 1]atomic.Uint64) {
	t.Helper()
	for i, call := range []string{"epoll_pwait", "recv", "sigtimedwait", "semtimedop", "nanosleep"} {
		if n := c[i].Load(); n != 0 {
			t.Errorf("%s returned early %d times", call, n)
		}
	}
}

func never(_, _ uint64) bool { return false }

func patience() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("HOTCRAFT_WAIT")); err == nil {
		return d // for slow machines
	}
	return 5 * time.Second
}

func sum(c *[counters + 1]atomic.Uint64) (n uint64) {
	for i := range counters {
		n += c[i].Load()
	}
	return n
}

// TestStandsStill checks that nothing runs during a pause, and that
// everything runs after it.
func TestStandsStill(t *testing.T) {
	cmd, c, p := startChild(t, int((12 * patience()).Milliseconds()))
	defer p.Close()
	defer Wait(cmd)
	defer cmd.Process.Kill()
	var total, worst time.Duration
	n := 0
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); n++ {
		var before, after uint64
		d, err := p.Do(never, func() error {
			before = sum(c)
			time.Sleep(200 * time.Microsecond)
			after = sum(c)
			return nil
		})
		if errors.Is(err, ErrUnavailable) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatalf("pause %d: %v", n, err)
		}
		if before != after {
			t.Fatalf("pause %d: the program went on counting, %d to %d", n, before, after)
		}
		total, worst = total+d, max(worst, d)
	}
	for i := range counters {
		v := c[i].Load()
		for end := time.Now().Add(patience()); c[i].Load() == v; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("thread %d doesn't run any more", i)
			}
		}
	}
	t.Logf("%d pauses, %v on average, %v at worst", n, total/time.Duration(n), worst)
}

// killWhileStopped kills another hotcraft at the moment when it has stopped the
// program.
func killWhileStopped(t *testing.T, pid int) {
	t.Helper()
	other := exec.Command(os.Args[0])
	other.Env = append(os.Environ(), fmt.Sprintf("PAUSE_TEST_STOP=%d", pid), "PAUSE_TEST_CHILD=")
	out, err := other.StdoutPipe()
	if err == nil {
		err = other.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	other.Process.Kill()
	other.Wait()
	if strings.Contains(line, ErrUnavailable.Error()) {
		t.Skip(line)
	} else if line != "stopped\n" {
		t.Fatalf("the other process says %q", line)
	}
}

// TestKilled kills hotcraft while the program stands still. All its threads
// must go on, and none may notice.
func TestKilled(t *testing.T) {
	t.Run("running", func(t *testing.T) {
		cmd, c, p := startChild(t, int((12 * patience()).Milliseconds()))
		p.Close()
		defer Wait(cmd)
		defer cmd.Process.Kill()
		for n := range 20 {
			killWhileStopped(t, cmd.Process.Pid)
			for i := range counters {
				v := c[i].Load()
				for end := time.Now().Add(patience()); c[i].Load() == v; time.Sleep(time.Millisecond) {
					if time.Now().After(end) {
						t.Fatalf("after %d times, thread %d doesn't run any more", n+1, i)
					}
				}
			}
		}
	})
	t.Run("waiting", func(t *testing.T) {
		if runtime.GOARCH == "arm64" {
			t.Skip("the kernel has decided by then that these calls return EINTR")
		}
		t.Setenv("PAUSE_TEST_WAITS", "1")
		cmd, c, p := startChild(t, 0)
		p.Close()
		defer Wait(cmd)
		defer cmd.Process.Kill()
		defer func() { syscall.Syscall(syscall.SYS_SEMCTL, uintptr(c[counters].Load()-1), 0, 0) }()
		for range 20 {
			killWhileStopped(t, cmd.Process.Pid)
			time.Sleep(2 * time.Millisecond)
		}
		early(t, c)
	})
}

// TestEnds pauses programs until they end. Their exit status must arrive,
// and nothing may hang.
func TestEnds(t *testing.T) {
	for i := range 40 {
		cmd, _, p := startChild(t, 20+i)
		done := make(chan error, 1)
		go func() { done <- Wait(cmd) }()
		var err error
		for err == nil {
			_, err = p.Do(never, func() error { return nil })
		}
		if errors.Is(err, ErrUnavailable) {
			cmd.Process.Kill()
			t.Skip(err)
		}
		select {
		case err := <-done:
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() != 7 {
				t.Fatalf("program %d ended with %v, want exit status 7", i, err)
			}
		case <-time.After(patience()):
			cmd.Process.Kill()
			t.Fatalf("program %d never ended; last pause: %v", i, err)
		}
		p.Close()
	}
}

func TestEnded(t *testing.T) {
	cmd := exec.Command("sleep", "1000")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	if Ended(pid) {
		t.Error("it runs")
	}
	cmd.Process.Kill()
	for end := time.Now().Add(10 * time.Second); !Ended(pid); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("nobody has waited for it yet, but it ended")
		}
	}
	if cmd.Wait(); !Ended(pid) {
		t.Error("it's gone")
	}
}
