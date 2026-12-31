package main

import (
	"bufio"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

func TestPrintRan(t *testing.T) {
	fs := []control.Function{{Name: "jump(Game&)", File: "/src/game/rules.cpp", Line: 42, Count: 1}, {Name: "beep", File: "/src/sound/beep.c", Line: 7, Count: 12}}
	var plain, numbered strings.Builder
	printRan(&plain, "/src/game", fs, false)
	printRan(&numbered, "/src", fs, true)
	if got := plain.String(); got != "rules.cpp:42: jump(Game&)\n/src/sound/beep.c:7: beep ×12\n" {
		t.Errorf("got\n%s", got)
	}
	if got := numbered.String(); got != "  1  game/rules.cpp:42: jump(Game&)\n  2  sound/beep.c:7: beep ×12\n" {
		t.Errorf("got\n%s", got)
	}
}

func TestEditor(t *testing.T) {
	for _, c := range []struct{ visual, editor, want string }{
		{"", "", `vi "$@" +7 /a b.c`},
		{"", "nano -w", `nano -w "$@" +7 /a b.c`},
		{"/usr/bin/code --wait", "nano", `/usr/bin/code --wait "$@" -g /a b.c:7`},
		{" ", "hx", `hx "$@" /a b.c:7`},
	} {
		t.Setenv("VISUAL", c.visual)
		t.Setenv("EDITOR", c.editor)
		args := slices.Delete(editor("/a b.c", 7).Args, 3, 4)
		if got := strings.Join(args[2:], " "); got != c.want {
			t.Errorf("got %s, want %s", got, c.want)
		}
	}
}

func TestTyped(t *testing.T) {
	in := &typed{r: bufio.NewReader(strings.NewReader("\n2\n"))}
	if s, ok := <-in.line(); s != "\n" || !ok {
		t.Errorf("Enter is %q", s)
	}
	in.next = nil
	if s := <-in.line(); s != "2\n" {
		t.Errorf("the answer is %q", s)
	}
	in.next = nil
	if s, ok := <-in.line(); ok {
		t.Errorf("at the end: %q", s)
	}
}

func TestMissing(t *testing.T) {
	got := missing(&session.Ran{Cut: true, Blind: []string{"spin()"}, Unknown: []string{"/b.c"}, Late: []string{"libx.so"}, Unfit: &session.Unfit{Of: 1, Optimised: []string{"/a.c"}, Options: []string{"-O2"}}})
	for _, s := range []string{"a save ended it early", "spin()", "isn't listed: /b.c", "isn't listed: libx.so", "a.c is built with -O2. Functions"} {
		if !strings.Contains(got, s) {
			t.Errorf("no %q in %s", s, got)
		}
	}
	if got := missing(&session.Ran{}); got != "" {
		t.Error(got)
	}
}
