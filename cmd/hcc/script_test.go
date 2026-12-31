package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOfSystem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.sh")
	for text, want := range map[string]string{
		"#!/bin/sh\n./app\n":               "/bin/sh",
		"#! /usr/bin/env bash\n":           "/usr/bin/env",
		"#!/opt/homebrew/bin/bash -e\napp": "",
		"\x7fELF":                          "",
	} {
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
		if got := ofSystem(path); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	if got := ofSystem("/bin/bash"); got != "/bin/bash" {
		t.Errorf("/bin/bash: %q", got)
	}
}
