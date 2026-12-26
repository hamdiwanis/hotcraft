package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func startCarry(t *testing.T, options ...string) (*app, state) {
	t.Helper()
	a := buildWith(t, "carry", framesOptions(t, options...))
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	first := a.next()
	a.carried(first, 16)
	return a, first
}

// carried checks that a new layout took nothing from the program.
func (a *app) carried(first state, size int) {
	a.t.Helper()
	st := a.next()
	n := st.num("tick")
	a.want(st, "pid", first["pid"], "lives", "3,7,3,30", "x", itoa(1+n)+","+itoa(1+2*n)+","+itoa(1+3*n),
		"slimes", "30", "coins", "3", "score", itoa(n), "same", "1", "size", itoa(size))
}

func (a *app) refused(said string, why ...string) {
	a.t.Helper()
	for _, w := range append(why, "not patched") {
		if !strings.Contains(said, w) {
			a.t.Errorf("want %q in: %s", w, said)
		}
	}
}

// unseen reports whether hotcraft can't look at stacks here, and checks that
// it refuses new layouts then.
func (a *app) unseen(first state) bool {
	a.t.Helper()
	a.patched(a.edit("other.cpp", "hero.x * 0", "hero.x * 0 + 5"), "extra(game::Hero const&)")
	if runtime.GOOS != "linux" || !a.signals() {
		return false
	}
	a.refused(a.edit("carry.h", "// NEW", "int hats[4] = {4};"), "the stacks of the threads can't be read")
	a.carried(first, 16)
	return true
}

func TestCarry(t *testing.T) {
	t.Parallel()
	a, first := startCarry(t)
	if a.unseen(first) {
		return
	}
	said := a.edit("carry.h", "// NEW", "// NEW\n\tint hats[3] = {4, 5, 6};")
	a.patched(said, "round(int)", "*")
	if !strings.Contains(said, "carries over game::Game, game::Hero; new memory for constant, local()::h, world") {
		t.Errorf("nothing about the new memory: %s", said)
	}
	a.carried(first, 32)
	a.patched(a.edit("other.cpp", "hero.x * 0 + 5", "hero.hats[0] * 100 + hero.hats[2]"), "extra(game::Hero const&)")
	a.want(a.next(), "extra", "406", "hooks", "1", "failed", "0")
	a.carried(first, 32)

	// Again, with the fields in another order, and with a type in a container.
	a.patched(a.edit("carry.h", "\tint lives = 3;\n", "", "int x = 1;", "int x = 1;\n\tint lives = 3;", "int hp;", "int hp;\n\tlong more[9] = {};"), "*")
	a.want(a.next(), "extra", "406", "hooks", "2")
	a.carried(first, 32)

	// Another function before one that is called through the table.
	const forgotten = "the virtual functions of game::Shape changed: an object that the hooks didn't make again can crash the program"
	if strings.Contains(said, "virtual functions") {
		t.Errorf("no virtual function changed: %s", said)
	}
	said = a.edit("carry.h", "virtual int sides()", "virtual int corners() { return 9; }\n\tvirtual int sides()")
	a.patched(said, "*")
	if !strings.Contains(said, forgotten) {
		t.Errorf("want %q in: %s", forgotten, said)
	}
	a.want(a.next(), "sides", "4", "hooks", "2")
	a.patched(a.edit("other.cpp", "shape.sides()", "shape.sides() * 10 + shape.corners()"), "count_sides(game::Shape&)")
	a.want(a.next(), "sides", "49")

	a.patched(a.edit("other.cpp", "hero.hats[0] * 100 + hero.hats[2]", "hero.x * 0"), "extra(game::Hero const&)")
	a.patched(a.edit("carry.h", "\n\tint hats[3] = {4, 5, 6};", ""), "*")
	a.carried(first, 16)
	a.touch("quit")
	a.ends(0)
	if out := strings.Join(a.snapshot(&a.out), "\n"); strings.Contains(out, "destroyed") {
		t.Error("the program destroyed the object that it had left behind")
	}
}

// The loop in main went on in new code before the layout changes.
func TestCarryMoved(t *testing.T) {
	t.Parallel()
	a, first := startCarry(t)
	a.moves("main.cpp", "\t\tframe(tick);\n", "\t\tint more = tick % 2;\n\t\tframe(tick);\n\t\tusleep(more);\n")
	a.moves("main.cpp", "usleep(more)", "usleep(more + 1)")
	a.carried(first, 16)
	if a.unseen(first) {
		return
	}
	a.patched(a.edit("carry.h", "// NEW", "// NEW\n\tint hats[3] = {4, 5, 6};"), "round(int)", "*")
	a.carried(first, 32)
	a.moves("main.cpp", "usleep(more + 1)", "usleep(more)")
	a.moves("main.cpp", "int more = tick % 2;", "Hero one = world.hero;\n\t\tint more = one.x % 2;")
	a.refused(a.edit("carry.h", "\n\tint hats[3] = {4, 5, 6};", ""), "still running: main")
	a.carried(first, 32)
}

func TestCarryRefused(t *testing.T) {
	t.Parallel()
	a, first := startCarry(t)
	if a.unseen(first) {
		return
	}
	hero := []string{"// NEW", "int hats[4] = {4};"}
	coin := []string{"int worth;", "int worth;\n\tint more = 0;"}

	a.refused(a.edit("carry.h", append(hero, coin...)...), "the layout of game::Coin changed")
	a.refused(a.edit("main.cpp", "using game::Game;", "using game::Game;\nHOTCRAFT_CARRIES(game::Coin);"), "game::Coin changed, but its HOTCRAFT_CARRIES is new")
	a.carried(first, 16)

	a.touch("nested")
	a.refused(a.edit("carry.h", coin[1], coin[0]), "still running: nested()")
	a.carried(first, 16)
	a.ran().ends("\n") // the functions of the refused patch still have their own code
	a.carried(first, 16)
	a.remove("nested")
	a.touch("busy")
	a.next()
	a.refused(a.edit("main.cpp", "usleep(1000);\n\tif", "usleep(1500);\n\tif"), "still running: slow()")
	a.remove("busy")
	a.want(a.next(), "hooks", "0")

	// A thread that goes there after the first look.
	a.touch("trap")
	a.next()
	a.refused(a.edit("main.cpp", "usleep(1500)", "usleep(1600)"), "still running: slow()")
	a.want(a.next(), "hooks", "1", "failed", "1", "extra", "5")
	a.carried(first, 16)
	a.remove("trap")
	a.remove("busy")

	// The new layout reaches the other file, although only this one is saved.
	a.next()
	a.patched(a.edit("main.cpp", "usleep(1600)", "usleep(1700)"), "is_constant(game::Hero const*)", "*")
	a.want(a.next(), "hooks", "2", "failed", "1")
	a.carried(first, 32)
}

// The program holds two lambdas. When the fields change places, each has the
// code that the other had.
func TestCarryLambdas(t *testing.T) {
	t.Parallel()
	a, first := startCarry(t)
	if a.unseen(first) {
		return
	}
	const x = "\tfirst = [](const Hero &h) { return h.x; };\n"
	a.patched(a.edit("main.cpp", "static void round(int tick) {\n", `static int (*first)(const Hero &), (*second)(const Hero &);
static void keep() {
	if (first) return;
`+x+`	second = [](const Hero &h) { return h.lives; };
}
static void round(int tick) {
	keep();
`, "extra(world.hero)", "10 * (first(world.hero) == world.hero.x) + (second(world.hero) == world.hero.lives)"), "round(int)", "*")
	a.want(a.next(), "extra", "11")
	a.patched(a.edit("carry.h", "\tint lives = 3;\n", "", "int x = 1;", "int x = 1;\n\tint lives = 3;"), "*")
	a.want(a.next(), "extra", "11", "hooks", "1")
	a.carried(first, 16)

	a.patched(a.edit("main.cpp", x, ""), "keep()")
	a.want(a.next(), "extra", "11")
	a.refused(a.edit("carry.h", "// NEW", "int hats[4] = {4};"), "a lambda that was removed may still use the old one: keep()")
	a.want(a.next(), "extra", "11", "hooks", "1")
}

func TestCarryImpossible(t *testing.T) {
	t.Parallel()
	a, first := startCarry(t, "-DREFUSED")
	if a.unseen(first) {
		return
	}
	a.refused(a.edit("carry.h", "// NEW", "int hats[4] = {4};"), "pointer holds the address of constant", "the objects in spare are destroyed at exit")
	a.carried(first, 16)
	const global = "\ninline std::vector<int> more{1};"
	a.refused(a.edit("carry.h", "*hero);", "*hero);"+global), "the new global more can't be set up together with a new layout")
	a.refused(a.edit("carry.h", global, "", "int hats[4] = {4};", "// NEW", "int hp;", "int hp;\n\tint more = 5;"), "game::Slime changed, and mine can't be moved")
	if said := a.edit("carry.h", "\n\tint more = 5;", ""); !strings.Contains(said, "no function changed") {
		t.Errorf("back to the old layout: %s", said)
	}
	a.refused(a.edit("carry.h", "virtual int sides()", "virtual int corners() { return 9; }\n\tvirtual int sides()"), "vtable for game::Odd")
	a.refused(a.edit("other.cpp", "long far;", "long far, further;"), "Twin is not the same type in main.cpp and other.cpp")
	a.want(a.next(), "sides", "3", "hooks", "0")
}

func (a *app) remove(name string) {
	a.t.Helper()
	if err := os.Remove(filepath.Join(a.dir, name)); err != nil {
		a.t.Fatal(err)
	}
}
