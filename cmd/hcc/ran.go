package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// function is one that ran.
type function struct {
	Name  string `json:"name"`
	File  string `json:"file"`
	Line  int    `json:"line"`
	Count uint64 `json:"count"`
}

// printRan lists functions the way compilers list mistakes, which terminals
// and editors know how to jump to. Files under dir are named from there.
func printRan(w io.Writer, dir string, fs []function, numbered bool) {
	for i, f := range fs {
		if numbered {
			fmt.Fprintf(w, "%3d  ", i+1)
		}
		file := f.File
		if rel, err := filepath.Rel(dir, file); err == nil && !strings.HasPrefix(rel, "..") {
			file = rel
		}
		times := ""
		if f.Count > 1 {
			times = fmt.Sprintf(" ×%d", f.Count)
		}
		fmt.Fprintf(w, "%s:%d: %s%s\n", file, f.Line, f.Name, times)
	}
}

// editor returns the command that opens a file at a line in the editor the
// user has set.
func editor(set, file string, line int) *exec.Cmd {
	at := fmt.Sprintf("%s:%d", file, line)
	args := []string{fmt.Sprintf("+%d", line), file}
	if words := strings.Fields(set); len(words) > 0 {
		switch filepath.Base(words[0]) {
		case "code", "code-insiders", "codium", "cursor", "windsurf":
			args = []string{"-g", at}
		case "subl", "zed", "hx", "helix":
			args = []string{at}
		}
	}
	cmd := exec.Command("sh", append([]string{"-c", set + ` "$@"`, "sh"}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd
}
