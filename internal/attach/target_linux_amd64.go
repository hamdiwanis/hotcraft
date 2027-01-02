package attach

import (
	"debug/elf"
	"fmt"
	"strings"
)

const (
	machine        = elf.EM_X86_64
	sysMemfdCreate = 319
	shadowStack    = "CET"
)

func shadowed(pid, tid int) bool {
	return hasShadow(fmt.Sprintf("/proc/%d/task/%d/status", pid, tid))
}

// hasShadow looks at a thread's status.
func hasShadow(path string) bool {
	return strings.Contains(status(path, "x86_Thread_features"), "shstk")
}
