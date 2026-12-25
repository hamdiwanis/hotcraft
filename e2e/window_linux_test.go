package e2e

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// screen is an X server without a monitor. It keeps its picture in a file.
type screen struct {
	t    *testing.T
	file string
}

func openScreen(t *testing.T, width, height int) *screen {
	t.Helper()
	if _, err := exec.LookPath("Xvfb"); err != nil {
		missing(t, "Xvfb")
	}
	dir := t.TempDir()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cmd := exec.Command("Xvfb", "-displayfd", "3", "-screen", "0", fmt.Sprintf("%dx%dx24", width, height), "-nolisten", "tcp", "-fbdir", dir)
	cmd.ExtraFiles = []*os.File{w}
	err = cmd.Start()
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(syscall.SIGTERM)
		cmd.Wait()
	})
	var number int
	if _, err := fmt.Fscan(r, &number); err != nil {
		t.Fatal("Xvfb didn't start: ", err)
	}
	t.Setenv("DISPLAY", fmt.Sprintf(":%d", number))
	return &screen{t, filepath.Join(dir, "Xvfb_screen0")}
}

type picture struct {
	width, height, line int
	pixels              []byte
}

// grab reads the picture. The file is a window dump, as xwd makes them.
func (s *screen) grab() picture {
	s.t.Helper()
	b, err := os.ReadFile(s.file)
	if err != nil {
		s.t.Fatal(err)
	}
	head := func(i int) int { return int(binary.BigEndian.Uint32(b[4*i:])) }
	const size, width, height, bits, line, colors = 0, 4, 5, 11, 12, 19
	if head(bits) != 32 {
		s.t.Fatalf("the screen has %d bits per pixel", head(bits))
	}
	return picture{head(width), head(height), head(line), b[head(size)+12*head(colors):]}
}

func (p picture) near(x, y int, color uint32) bool {
	got := binary.LittleEndian.Uint32(p.pixels[y*p.line+4*x:])
	for i := 0; i < 24; i += 8 {
		if d := int(got>>i&255) - int(color>>i&255); d < -4 || d > 4 {
			return false
		}
	}
	return true
}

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
	t.Setenv("SDL_VIDEODRIVER", "x11")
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
