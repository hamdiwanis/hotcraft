package e2e

import (
	"os"
	"testing"
)

// Two files each have a Timer and a Node. The program has the functions of one.
func TestTwins(t *testing.T) {
	t.Parallel()
	a := build(t, "twins")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	before := a.next()
	const why = "first.cpp and main.cpp each have a function "
	for _, e := range [][3]string{
		{"main.cpp", "a = b = 0", "a = b = 1"},
		{"first.cpp", "a = 0", "a = 1"},
	} {
		a.refused(a.edit(e[0], e[1], e[2]), why+"Node::clear()")
		a.want(a.next(), "mine", before["mine"], "first", before["first"])
		a.edit(e[0], e[2], e[1])
	}
	a.refused(a.edit("main.cpp", "return 10", "return 20"), why+"Timer::stop()")
	a.want(a.next(), "mine", before["mine"], "first", before["first"])
	a.patched(a.edit("first.cpp", "return 10", "return 20"), "Timer::stop()")
	a.want(a.next(), "mine", "20", "first", "207")
	a.patched(a.edit("first.cpp", "two.after = 7", "two.after = 8"), "first()")
	a.want(a.next(), "mine", "20", "first", "208")
}
