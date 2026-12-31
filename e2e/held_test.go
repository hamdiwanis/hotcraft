package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

// TestHeld removes functions that the program still has a pointer to, and
// changes a struct whose objects it carries over.
func TestHeld(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "held", framesOptions(t))
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.next()
	all := []string{"plain", "header", "static", "template", "member", "function", "virtual", "thread", "called"}
	right := func(size int) {
		t.Helper()
		a.next()
		st := a.next()
		a.want(st, "size", itoa(size))
		for _, n := range all {
			a.want(st, n, "7")
		}
	}
	right(8)
	field := []string{"// NEW", "int hat = 5;"}

	// These may be removed: nothing has a pointer to the first, and the file of
	// the other has no Hero.
	a.edit("main.cpp", "called(*hero)", "hero->x", "int called(Hero &h) { return h.x; }", "")
	if runtime.GOOS == "linux" && a.signals() {
		return // no new layouts at all
	}
	a.edit("other.cpp", "int unrelated(int n) { return n; }", "", "= unrelated;", "= unrelated2;")
	a.patched(a.edit("hero.h", field...), "round(int)", "*")
	right(12)
	a.patched(a.edit("hero.h", field[1], field[0]), "round(int)", "*")
	right(8)

	for _, h := range []struct {
		name   string
		main   []string // pairs, each in a save of its own
		header []string // in the save that changes the struct
	}{
		{"plain(Hero*)", []string{"a = plain;", "a = plain2;", "int plain(Hero *h) { return h->x; }", "// gone"}, nil},
		{"hidden(void*)", []string{"c = hidden;", "c = hidden2;", "static int hidden(void *user) { return ((Hero *)user)->x; }", "// gone"}, nil},
		{"int times<1>(Hero&)", []string{"d = times<1>;", "d = times<2>;"}, nil},
		{"by_ref(Hero&)", []string{"f = by_ref;", "f = by_ref2;", "int by_ref(Hero &h) {", "int by_ref(Hero &h, int) {"}, nil},
		{"Spy::see(Hero&)", []string{"shape = new Spy;", "shape = new Shape;"}, nil},
		{"in_header(Hero*)", []string{"b = in_header;", "b = plain;"}, []string{"inline int in_header(Hero *h) { return h->x; }", "// gone"}},
		{"Hero::member()", []string{"e = &Hero::member;", "e = &Hero::kept;"}, []string{"int member() { return x; }", "// gone"}},
	} {
		for i := 0; i < len(h.main); i += 2 {
			a.edit("main.cpp", h.main[i], h.main[i+1])
		}
		a.held(h.name, a.edit("hero.h", append(h.header, field...)...))
		right(8)
		a.edit("hero.h", field[1], field[0])
		if h.header != nil {
			a.edit("hero.h", h.header[1], h.header[0])
		}
		for i := len(h.main); i > 0; i -= 2 {
			a.edit("main.cpp", h.main[i-1], h.main[i-2])
		}
	}
}

func (a *app) held(name, said string) {
	a.t.Helper()
	if strings.Contains(said, "✓") {
		a.next()
		a.t.Errorf("%s: %s\n%v", name, said, a.next())
		return
	}
	a.refused(said, "Hero changed, and the program may still have a pointer to a function that was removed", name)
}

// TestHeldThread removes the start routine of a thread that goes on.
func TestHeldThread(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "held", framesOptions(t))
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.next()
	a.touch("thread")
	a.next()
	a.patched(a.edit("main.cpp", "&t, 0, worker,", "&t, 0, idle,", "static void *worker(void *) { for (;;) look(), usleep(1000); }", "", "static void look()", "void looked()"), "thread()", "*")
	a.held("look(), worker(void*)", a.edit("hero.h", "// NEW", "int hat = 5;"))
	a.want(a.next(), "thread", "7", "size", "8")
}
