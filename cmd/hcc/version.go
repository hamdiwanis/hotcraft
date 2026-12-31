package main

import (
	"runtime/debug"
	"strings"
)

// version is set by the release build. go install and go build leave it empty.
var version string

func versionText() string {
	if version != "" {
		return version
	}
	if b, ok := debug.ReadBuildInfo(); ok && b.Main.Version != "" {
		return strings.TrimPrefix(b.Main.Version, "v")
	}
	return "(unknown)"
}
