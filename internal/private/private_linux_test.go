package private

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

// In another container, this process's pid doesn't exist.
func TestCleanInAnotherContainer(t *testing.T) {
	temp(t)
	dir, err := Temporary()
	if err != nil {
		t.Fatal(err)
	}
	clean := func() {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "PRIVATE_TEST_CLEAN=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID,
			UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Geteuid(), HostID: os.Geteuid(), Size: 1}},
		}
		if err := cmd.Start(); err != nil {
			t.Skip(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	if clean(); !exists(dir) {
		t.Error("the folder of a running hcc is gone")
	}
	held[dir].Close()
	if clean(); exists(dir) {
		t.Error("the folder of one that ended is still there")
	}
	delete(held, dir)
}
