package session

import (
	"fmt"
	"os"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

func traced(pid int) bool {
	tracer := 0
	fmt.Sscan(status(pid, "TracerPid"), &tracer)
	return tracer != 0 && tracer != os.Getpid()
}

func stopped(pid int) bool {
	state := status(pid, "State")
	return strings.HasPrefix(state, "T") || strings.HasPrefix(state, "t") && traced(pid)
}

func status(pid int, name string) string {
	b, _ := os.ReadFile(pause.Proc(pid, "status"))
	_, rest, _ := strings.Cut(string(b), "\n"+name+":")
	return strings.TrimSpace(rest)
}
