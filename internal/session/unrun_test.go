package session

import (
	"slices"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestUnrun(t *testing.T) {
	at := func(line int) obj.Place { return obj.Place{File: "a.h", Line: line} }
	f := func(name, source string, line, patch int, recast, ran bool, inlined ...obj.Place) Function {
		return Function{Name: name, of: &part{unit: &unit{Entry: compdb.Entry{Source: source}}}, Place: at(line), run: run{patch: patch, recast: recast, inlined: inlined, ran: ran}}
	}
	for _, c := range []struct {
		what string
		list []Function
		want []string
	}{
		{"alone", []Function{f("a()", "a.cpp", 1, 1, false, false), f("b()", "a.cpp", 2, 1, false, true)}, []string{"a()"}},
		{"a copy in another file", []Function{f("a()", "a.cpp", 1, 1, false, false), f("a()", "b.cpp", 1, 1, false, true)}, nil},
		{"another function with that name", []Function{f("a()", "a.cpp", 1, 1, false, false), f("a()", "b.cpp", 2, 1, false, true)}, []string{"a()"}},
		{"the copy ran in an older patch", []Function{f("a()", "a.cpp", 1, 2, false, false), f("a()", "b.cpp", 1, 1, false, true)}, []string{"a()"}},
		{"another instance of a template", []Function{f("int t<int>(int)", "a.cpp", 1, 1, false, false), f("long t<long>(long)", "a.cpp", 1, 1, false, true)}, []string{"int t<int>(int)"}},
		{"specialised C++", []Function{f("a(int)", "a.cpp", 1, 1, false, false), f("a(int) [clone .isra.0]", "a.cpp", 1, 1, false, true)}, nil},
		{"specialised C", []Function{f("a.part.0", "a.c", 1, 1, false, false), f("a", "a.c", 1, 1, false, true)}, nil},
		{"inlined", []Function{f("a()", "a.cpp", 1, 1, false, false), f("b()", "a.cpp", 2, 1, false, true, at(1))}, nil},
		{"inlined where nothing ran", []Function{f("a()", "a.cpp", 1, 1, false, false), f("b()", "a.cpp", 2, 1, false, false, at(1))}, []string{"a()", "b()"}},
		{"with new parameters, and a caller ran", []Function{f("a()", "a.cpp", 1, 1, true, false), f("b()", "a.cpp", 2, 1, false, true)}, nil},
		{"with new parameters", []Function{f("a()", "a.cpp", 1, 2, true, false), f("b()", "a.cpp", 2, 1, false, true)}, []string{"a()"}},
	} {
		judge(c.list)
		var got []string
		for _, f := range c.list {
			if f.Unrun {
				got = append(got, f.Name)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q didn't run, want %q", c.what, got, c.want)
		}
	}
}

// A function whose old code may still run isn't one that nothing calls.
func TestUnrunOpen(t *testing.T) {
	call := &old{body: &body{code: "old"}}
	s := &Session{running: running{
		patched:  []Function{{Name: "f()", of: &part{unit: &unit{}}, run: run{at: 1, patch: 1, recast: true}}},
		replaced: map[uint64]*replaced{1: {live: &body{code: "new"}, old: []*old{call}}},
	}}
	if names, known := s.Unrun(); known {
		t.Errorf("Look hasn't found out yet, but %q didn't run", names)
	}
	call.done = true
	if names, known := s.Unrun(); !known || !slices.Equal(names, []string{"f()"}) {
		t.Errorf("%q, %v", names, known)
	}
}
