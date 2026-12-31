package attach

import (
	"bytes"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/pause"
	"github.com/hamdiwanis/hotcraft/internal/private"
)

type target struct {
	fd int // stands for the process, unlike a number that is used again
	p  *process
}

// Open looks at a running program and checks that the agent can be loaded into
// it. It changes nothing there.
func Open(pid int) (*Target, error) {
	for try := 0; ; try++ {
		t, err := open(pid)
		if err == nil || try == 5 || !errors.Is(err, errReplaced) {
			return t, err
		}
	}
}

// errReplaced says that the program has called exec in the meantime.
var errReplaced = errors.New("the program keeps starting others in its place; try again")

func open(pid int) (*Target, error) {
	t := &Target{PID: pid}
	var err error
	if t.fd, err = pause.PIDFD(pid); err == syscall.ENOSYS {
		return nil, errors.New("hcc attach needs Linux 5.6 or newer")
	} else if err != nil {
		return nil, fmt.Errorf("there is no program with pid %d", pid)
	}
	if t.Exe, err = os.Readlink(t.proc("exe")); err == nil {
		t.p, err = openProcess(pid)
	}
	if err == nil {
		err = t.check()
	} else if errors.Is(err, os.ErrPermission) {
		err = denied(pid)
	} else {
		err = fmt.Errorf("pid %d isn't a program that can be edited: %w", pid, err)
	}
	if err != nil {
		t.Close()
		return nil, err
	}
	return t, nil
}

func (t *Target) proc(name string) string { return pause.Proc(t.PID, name) }

func (t *Target) Close() {
	syscall.Close(t.fd)
	if t.p != nil {
		t.p.mem.Close()
	}
}

// Wait waits until the program ends.
func (t *Target) Wait() { pause.WaitFD(t.fd) }

// Left is for macOS: here, Open has looked at what an earlier hcc has left.
func (t *Target) Left() error { return nil }

// denied says why this user may not look into a program, and what to do.
func denied(pid int) error {
	if fi, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); err == nil && os.Geteuid() != 0 {
		if uid := private.Owner(fi); uid != os.Geteuid() {
			who := strconv.Itoa(uid)
			if u, err := user.LookupId(who); err == nil {
				who = u.Username
			}
			return fmt.Errorf("pid %d belongs to %s: run hcc as that user or with sudo", pid, who)
		}
	}
	scope, _ := os.ReadFile("/proc/sys/kernel/yama/ptrace_scope")
	switch strings.TrimSpace(string(scope)) {
	case "1", "2":
		return errors.New("this system lets only root look into a program that is already running (kernel.yama.ptrace_scope): use sudo hcc attach, or start the program with hcc run")
	case "3":
		return errors.New("this system lets nobody look into a running program (kernel.yama.ptrace_scope is 3)")
	}
	return fmt.Errorf("the system doesn't let hcc look into pid %d (ptrace); a container needs the capability SYS_PTRACE for that", pid)
}

// check fails if the program isn't fit for the agent.
func (t *Target) check() error {
	st := t.proc("status")
	if n := status(st, "TracerPid"); n != "0" && n != "" {
		name, _ := os.ReadFile("/proc/" + n + "/comm")
		return fmt.Errorf("another program looks into this one: %s, pid %s. End that first", strings.TrimSpace(string(name)), n)
	}
	switch s, _, _ := strings.Cut(status(st, "State"), " "); s {
	case "T":
		return fmt.Errorf("the program is stopped; let it go on first, with fg or kill -CONT %d", t.PID)
	case "Z", "X", "":
		return errors.New("the program has ended")
	}
	if ids := strings.Fields(status(fmt.Sprintf("/proc/%d/status", t.PID), "NSpid")); len(ids) > 0 && ids[len(ids)-1] != strconv.Itoa(t.PID) {
		return errNamespace
	}
	// The thread of an hcc that has just ended may need a moment to end too.
	for end := time.Now().Add(500 * time.Millisecond); t.edited(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			return edited(t.p.note())
		}
	}
	t.Note = t.p.note()
	if err := left(t.Note); err != nil {
		return err
	}

	f, err := os.Open(t.proc("exe"))
	if err != nil {
		return err
	}
	defer f.Close()
	if now, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd())); err != nil {
		return err
	} else if now != t.Exe {
		return errReplaced
	}
	there, err := f.Stat()
	if err != nil {
		return err
	}
	if here, err := os.Stat(t.Exe); err != nil || !os.SameFile(here, there) {
		own, err1 := os.Readlink("/proc/self/ns/mnt")
		its, err2 := os.Readlink(t.proc("ns/mnt"))
		if err1 == nil && err2 == nil && own != its {
			return errors.New("the program sees other files than hcc (it has a mount namespace of its own), most likely in a container. Run hcc in there")
		}
		return fmt.Errorf("%s isn't the file that the program was started from any more, most likely because it was built again. Start the program again", strings.TrimSuffix(t.Exe, " (deleted)"))
	}
	e, err := elf.NewFile(f)
	if err != nil {
		return err
	}
	if e.Class != elf.ELFCLASS64 || e.Machine != elf.EM_X86_64 {
		return errors.New("the program is built for another kind of CPU than hcc")
	}
	i := slices.IndexFunc(e.Progs, func(p *elf.Prog) bool { return p.Type == elf.PT_INTERP })
	if i < 0 {
		return errors.New("the program is statically linked, so it can't load hotcraft's agent. Link it without -static")
	}
	if loader, _ := io.ReadAll(e.Progs[i].Open()); bytes.Contains(loader, []byte("ld-musl")) {
		return errors.New("the program uses musl; hotcraft's agent needs glibc")
	}
	return t.unchanged(e)
}

// unchanged fails if the program's code isn't what its file has: then the file
// doesn't say what is running.
func (t *Target) unchanged(e *elf.File) error {
	base := t.p.entry - e.Entry
	for _, s := range e.Progs {
		if s.Type != elf.PT_LOAD || s.Flags&elf.PF_X == 0 {
			continue
		}
		a, b := make([]byte, 1<<20), make([]byte, 1<<20)
		for at := uint64(0); at < s.Filesz; at += uint64(len(a)) {
			n := min(uint64(len(a)), s.Filesz-at)
			if _, err := s.ReadAt(a[:n], int64(at)); err != nil {
				return err
			}
			if _, err := t.p.mem.ReadAt(b[:n], int64(base+s.Vaddr+at)); err != nil {
				return err
			}
			if !bytes.Equal(a[:n], b[:n]) {
				return errPatched
			}
		}
	}
	return nil
}

// note returns what the last hcc has left in the program about itself, or nil.
func (p *process) note() (n *agent.Note) {
	maps, _ := os.ReadFile(p.proc("maps"))
	for l := range strings.Lines(string(maps)) {
		f := strings.SplitN(l, " ", 6) // range, permissions, offset, device, file number, path
		if len(f) < 6 || !strings.HasPrefix(f[1], "rw") || !IsAgent(f[5]) {
			continue
		}
		var from, to uint64
		fmt.Sscanf(f[0], "%x-%x", &from, &to)
		b := make([]byte, min(to-from, 1<<20))
		p.mem.ReadAt(b, int64(from))
		n = last(n, b)
	}
	return n
}

// edited reports whether the agent has a connection: its thread ends with it.
func (t *Target) edited() bool {
	tasks, _ := os.ReadDir(fmt.Sprintf("/proc/%d/task", t.PID))
	return slices.ContainsFunc(tasks, func(d os.DirEntry) bool {
		name, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%s/comm", t.PID, d.Name()))
		return strings.TrimSpace(string(name)) == agentName
	})
}

// borrowable fails if a thread may be killed for running the loader.
func borrowable(pid, tid int) error {
	if pause.Restricted(pid, tid) {
		return errors.New("the program restricts its own system calls (seccomp) and could be killed for loading the agent")
	}
	if shadowed(fmt.Sprintf("/proc/%d/task/%d/status", pid, tid)) {
		return errors.New("the program runs with a shadow stack (CET), which could end it for loading the agent. Start it with hcc run")
	}
	return nil
}

// shadowed looks at a thread's status.
func shadowed(path string) bool {
	return strings.Contains(status(path, "x86_Thread_features"), "shstk")
}
