//go:build !windows

package main

import "os"

func main() {
	os.Stderr.WriteString("this experiment only runs on Windows\n")
	os.Exit(1)
}
