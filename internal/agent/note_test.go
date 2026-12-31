package agent

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestNote(t *testing.T) {
	var n Note
	n.PID = 7
	if n.Changed() {
		t.Error("nothing was patched yet")
	}
	var many []string
	for i := range 6000 {
		many = append(many, strings.Repeat("a", i%5)+"<b>")
	}
	n.Add([]string{"b()", "a()"})
	n.Add(many)
	n.Add([]string{"a()"})
	if want := []string{"<b>", "a()", "a<b>", "aa<b>", "aaa<b>", "aaaa<b>", "b()"}; !slices.Equal(n.Patched, want) {
		t.Errorf("patched %q, want %q", n.Patched, want)
	}

	for _, c := range []struct{ functions, long, kept int }{{3, 10, 3}, {500, 10, 20}, {500, 1000, 3}, {2, 5000, 0}} {
		var n Note
		for i := range c.functions {
			n.Patched = append(n.Patched, strings.Repeat("x", c.long)+string(rune('a'+i%26)))
		}
		text := n.text()
		if len(text) > noteRoom {
			t.Errorf("%+v: %d bytes", c, len(text))
		}
		got, ok := FindNote([]byte("\x00before" + noteMark + string(text) + "\x00\x00after"))
		if !ok || !got.Changed() || len(got.Patched) != c.kept || got.More != c.functions-c.kept {
			t.Errorf("%+v: found %v, %d and %d more", c, ok, len(got.Patched), got.More)
		}
	}
	n = Note{PID: 7, Libraries: []Edited{{Path: "/b", PID: 6}, {Path: "/a", PID: 6}}}
	n.AddLibrary("/b")
	got, _ := FindNote([]byte(noteMark + string(n.text())))
	if l := got.Libraries; got.Changed() || len(l) != 2 || l[0].Path != "/a" || l[0].PID != 6 || l[1].Path != "/b" || l[1].PID != 7 || !l[1].At.Equal(n.At) {
		t.Errorf("libraries %v", l)
	}
	for i := range 100 {
		n.AddLibrary(fmt.Sprintf("/%0100d", i))
	}
	if got, ok := FindNote([]byte(noteMark + string(n.text()))); !ok || !got.Changed() {
		t.Errorf("libraries without room leave %+v", got)
	}

	for _, other := range []string{"", noteMark, noteMark + "\x00\x00", noteMark + `{"PID":`} {
		if _, ok := FindNote([]byte(other)); ok {
			t.Errorf("%q is taken for a note", other)
		}
	}
}
