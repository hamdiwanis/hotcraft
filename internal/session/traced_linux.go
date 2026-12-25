package session

import (
	"fmt"
	"os"
	"strings"
)

func traced(pid int) bool {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	_, rest, _ := strings.Cut(string(b), "\nTracerPid:")
	tracer := 0
	fmt.Sscan(rest, &tracer)
	return tracer != 0 && tracer != os.Getpid()
}
