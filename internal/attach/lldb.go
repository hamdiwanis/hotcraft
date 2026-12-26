package attach

import (
	"context"
	_ "embed"
	"os"
	"os/exec"
	"strconv"

	"github.com/hamdiwanis/hotcraft/internal/child"
)

//go:embed lldb.py
var script string

// lldb is the command that loads the agent into a program on macOS. It runs the
// script with hcc's rights, so the script is in no file that others can change.
func lldb(ctx context.Context, pid int, lib, sock string) *exec.Cmd {
	cmd := child.Alone(exec.CommandContext(ctx, "lldb", "--no-lldbinit", "--batch", "-p", strconv.Itoa(pid), "-o", `script import os; exec(os.environ["HOTCRAFT_ATTACH_SCRIPT"], {})`))
	cmd.Env = append(os.Environ(), "HOTCRAFT_ATTACH_SCRIPT="+script, "HOTCRAFT_ATTACH_LIB="+lib, "HOTCRAFT_ATTACH_SOCKET="+sock)
	return cmd
}
