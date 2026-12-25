package main

import (
	"path/filepath"
	"runtime"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/image"
)

// runs returns what runs a script, or nothing if the file isn't one.
func runs(path string) string {
	if f, err := image.Look(path); err == nil {
		return f.Script
	}
	return ""
}

const unshield = "Use a shell from another place, such as Homebrew's, or start the program itself"

// shielded returns the program that keeps a command from passing hotcraft's
// agent on: on macOS, those that belong to the system do.
func shielded(command string) string {
	if runtime.GOOS == "darwin" {
		return ofSystem(command)
	}
	return ""
}

func ofSystem(command string) string {
	if by := runs(command); by != "" {
		command = by
	}
	if slices.Contains([]string{"/bin", "/sbin", "/usr/bin", "/usr/sbin"}, filepath.Dir(command)) {
		return command
	}
	return ""
}
