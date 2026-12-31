package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const eyes = "draw_eyes(x + 6 * side, y - 8, 4.6f, 3.6f, 1.2f * side, std::fmod(game.time, 3.1f) < 0.12f);\n"

// missing skips a test that needs something. CI has to have it.
func missing(t *testing.T, what string) {
	t.Helper()
	if os.Getenv("CI") != "" {
		t.Fatal(what + " is not installed")
	}
	t.Skip(what + " is not installed")
}

func need(t *testing.T, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			missing(t, tool)
		}
	}
}

// startGame starts a copy of examples/game, which plays itself.
func startGame(t *testing.T) *app {
	t.Helper()
	if exec.Command("pkg-config", "--exists", "sdl3").Run() != nil {
		missing(t, "SDL3")
	}
	if _, err := exec.LookPath("cmake"); err != nil {
		missing(t, "CMake")
	}
	dir := tempDir(t)
	a := &app{t: t, dir: dir, done: make(chan error, 1)}
	files, _ := filepath.Glob("../examples/game/*.*")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, filepath.Base(f)), b, 0o644)
	}
	a.sh("cmake", "-B", "build")
	a.launch("", []string{"-p", dir + "/build", "-build", "cmake --build '" + dir + "/build'"}, dir+"/build/game", "--auto")
	a.waitLog("watching")
	return a
}

// The edits that the game's README suggests. It shows no window.
func TestGame(t *testing.T) {
	t.Setenv("SDL_VIDEODRIVER", "dummy")
	t.Setenv("SDL_RENDER_DRIVER", "software")
	a := startGame(t)

	a.patched(a.edit("rules.cpp", "jump_speed = 780", "jump_speed = 1100"), "update(Game&, Input const&, float)")
	a.patched(a.edit("rules.cpp", "gravity = 2000", "gravity = 900"), "update(Game&, Input const&, float)")
	a.patched(a.edit("draw.cpp", "sky_top = 0x3d9be9", "sky_top = 0x2b1b4d", "sky_bottom = 0xdcf3ff", "sky_bottom = 0xff9e6d"), "draw_sky(Game const&)", "*")
	a.patched(a.edit("draw.cpp", eyes, eyes+"\tbox(x - 11, y - 43, 22, 23, 3, 0x2b2b3a);\n"), "draw_hero(Hero const&, Game const&)")
	a.patched(a.edit("level.cpp", "          o   ===  ", "    ===   o   ===  "), "*")
	a.patched(a.edit("rules.cpp", "slime.speed * dt", "slime.speed * dt * 3"), "move_slime(Slime&, float)")
	if said := a.edit("rules.cpp", "game.time += dt;", "game.time += dt"); !strings.Contains(said, "compile error") {
		t.Errorf("want a compile error: %s", said)
	}

	from := len(a.snapshot(&a.log))
	a.edit("rules.cpp", "game.time += dt", "game.time += dt; *(int *)8 = 1;")
	a.waitLogFrom(from, "It waits")
	a.edit("rules.cpp", " *(int *)8 = 1;", "")
	a.waitLogFrom(from, "the program goes on")
	from = len(a.snapshot(&a.log))
	a.edit("game.h", "int facing; // -1 or 1", "int facing; // -1 or 1\n\tint lives;")
	a.waitLogFrom(from, "the layout of Hero changed")
	a.waitLogFrom(from, "● restarted")
}
