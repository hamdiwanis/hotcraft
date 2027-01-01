package session

import (
	"os/exec"
	"runtime"
	"syscall"
	"testing"
)

func TestStoppedByHCC(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	pid := cmd.Process.Pid
	stop, done := make(chan error), make(chan bool)
	var trace func()
	trace = func() {
		runtime.LockOSThread()
		if syscall.Gettid() == syscall.Getpid() { // the first thread has the number of the process
			go trace()
			<-done
			return
		}
		err := syscall.PtraceAttach(pid)
		if err == nil {
			_, err = syscall.Wait4(pid, nil, syscall.WALL, nil)
		}
		stop <- err
		<-done
		stop <- syscall.PtraceDetach(pid)
	}
	go trace()
	if err := <-stop; err != nil {
		t.Skip("ptrace:", err)
	}
	if traced(pid) || stopped(pid) {
		t.Errorf("hcc's own stop counts as another's: traced %v, stopped %v", traced(pid), stopped(pid))
	}
	close(done)
	if err := <-stop; err != nil {
		t.Fatal(err)
	}
	cmd.Process.Signal(syscall.SIGSTOP)
	for !stopped(pid) {
		runtime.Gosched()
	}
}
