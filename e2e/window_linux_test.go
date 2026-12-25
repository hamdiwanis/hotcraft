package e2e

import (
	"strings"
	"testing"
	"time"
)

// top returns how far from the top the color first appears in size by size
// pixels.
func (p picture) top(color uint32, size int) int {
	for y := 0; y+size <= p.height; y++ {
		for x, run := 0, 0; x < p.width; x++ {
			if run++; !p.near(x, y, color) {
				run = 0
			}
			if run < size {
				continue
			}
			full := true
			for i := 1; i < size && full; i++ {
				for j := range size {
					full = full && p.near(x-j, y+i, color)
				}
			}
			if full {
				return y
			}
		}
	}
	return p.height
}

// TestGameWindow makes the edits of the demo in a real window, and looks for
// each of them in the picture.
func TestGameWindow(t *testing.T) {
	const width, height = 960, 540
	s := openScreen(t, width, height)
	t.Setenv("SDL_RENDER_DRIVER", "software")
	a := startGame(t)
	const day, evening, scarf, black = 0x3d9be9, 0x2b1b4d, 0x2ec4b6, 0x2b2b3a
	sky := func(color uint32) bool { return s.grab().near(2, 2, color) }
	a.poll("the game's window", func() bool { return sky(day) })

	// The scarf shows where the hero is. With the old rules it never gets
	// further up than 127, and with the new ones it does within 4 s.
	a.poll("the hero", func() bool { return s.grab().top(scarf, 3) < height })
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if y := s.grab().top(scarf, 3); y < 115 {
			t.Fatalf("the hero jumps as high as %d before the edit", y)
		}
	}
	a.patched(a.edit("rules.cpp", "jump_speed = 780", "jump_speed = 1100"), "update(Game&, Input const&, float)")
	a.poll("a higher jump", func() bool { return s.grab().top(scarf, 3) < 100 })

	if !sky(day) {
		t.Error("the sky changed before the edit")
	}
	a.patched(a.edit("draw.cpp", "sky_top = 0x3d9be9", "sky_top = 0x2b1b4d", "sky_bottom = 0xdcf3ff", "sky_bottom = 0xff9e6d"), "draw_sky(Game const&)", "*")
	a.poll("the evening sky", func() bool { return sky(evening) })

	if s.grab().top(black, 14) < height {
		t.Error("the hero has a hat before the edit")
	}
	a.patched(a.edit("draw.cpp", eyes, eyes+"\tbox(x - 18, y - 24, 36, 5, 2, 0x2b2b3a);\n\tbox(x - 11, y - 43, 22, 21, 3, 0x2b2b3a);\n"), "draw_hero(Hero const&, Game const&)")
	a.poll("a hat", func() bool {
		p := s.grab()
		hat := p.top(black, 14)
		return hat < height && hat < p.top(scarf, 3)
	})
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "restarted") {
		t.Error("the game was started again")
	}
}
