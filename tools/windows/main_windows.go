// This is an experiment: it replaces functions of a running program on Windows that were changed
// between two object files of a source. docs/spike-results.md says what came out of it.
package main

import (
	"fmt"
	"os"
	"strconv"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("usage: windows PID OLD.obj NEW.obj")
	}
	pid, err := strconv.ParseUint(args[0], 10, 32)
	if err != nil {
		return err
	}
	g, err := attach(uint32(pid))
	if err != nil {
		return err
	}
	was, err := readObject(args[1])
	if err != nil {
		return err
	}
	is, err := readObject(args[2])
	if err != nil {
		return err
	}
	if err := g.learn("", was); err != nil {
		return err
	}
	names, stood, err := g.patch("", was, is)
	if err != nil {
		return err
	}
	fmt.Printf("patched %v, the program stood still for %v\n", names, stood)
	return nil
}
