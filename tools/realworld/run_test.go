package main

import "testing"

func TestUnrun(t *testing.T) {
	const note = "hcc · not run since the patch: "
	for says, want := range map[string]bool{
		"hcc ✓ patched f · 5ms\n": false,
		"hcc ✓ patched f · 5ms\n" + note + "f. If it only runs at startup, build and start the program again\n":                                true,
		"hcc ✓ patched f, g · 5ms\n" + note + "f. If it only runs at startup, build and start the program again\n":                             false,
		"hcc ✓ patched f(int, int), g · 5ms\n" + note + "f(int, int), g. If it only runs at startup, press Ctrl-\\ to restart with it\n":       true,
		"hcc ✓ patched f · 5ms\n" + note + "ff. If it only runs at startup, build and start the program again\n":                               false,
		"hcc ↻ not patched: build and start the program again\n" + note + "f. If it only runs at startup, build and start the program again\n": false,
	} {
		if got := unrun(says); got != want {
			t.Errorf("%q: %v", says, got)
		}
	}
}
