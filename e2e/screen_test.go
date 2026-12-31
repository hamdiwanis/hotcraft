package e2e

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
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
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said
	err = cmd.Start()
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	t.Cleanup(func() {
		select {
		case err := <-ended:
			t.Logf("Xvfb ended by itself (%v):\n%s", err, said.String())
		default:
			cmd.Process.Signal(syscall.SIGTERM)
			<-ended
		}
	})
	var number int
	if _, err := fmt.Fscan(r, &number); err != nil {
		t.Fatal("Xvfb didn't start: ", err)
	}
	t.Setenv("DISPLAY", fmt.Sprintf(":%d", number))
	t.Setenv("SDL_VIDEODRIVER", "x11")
	return &screen{t, filepath.Join(dir, "Xvfb_screen0")}
}

// display returns nil if there is no Xvfb.
func display(t *testing.T) *screen {
	t.Helper()
	if _, err := exec.LookPath("Xvfb"); err != nil || runtime.GOOS != "linux" {
		return nil
	}
	return openScreen(t, 800, 600)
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

func (p picture) at(x, y int) uint32 {
	return binary.LittleEndian.Uint32(p.pixels[y*p.line+4*x:]) & 0xffffff
}

func (p picture) near(x, y int, color uint32) bool {
	got := p.at(x, y)
	for i := 0; i < 24; i += 8 {
		if d := int(got>>i&255) - int(color>>i&255); d < -4 || d > 4 {
			return false
		}
	}
	return true
}

func (p picture) count(color uint32) (n int) {
	for y := range p.height {
		for x := range p.width {
			if p.at(x, y) == color {
				n++
			}
		}
	}
	return n
}
