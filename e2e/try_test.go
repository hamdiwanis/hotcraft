package e2e

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Runs with HOTCRAFT_TRY=DIR, where screenshots go if there is Xvfb.
func TestTryDoom(t *testing.T) {
	shots := os.Getenv("HOTCRAFT_TRY")
	if shots == "" {
		t.Skip("HOTCRAFT_TRY is not set: it downloads Doom")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SDL_AUDIODRIVER", "dummy")
	t.Setenv("SDL_VIDEODRIVER", "dummy")
	screen := display(t)
	shoot := func(name string) (brightness uint64) {
		if screen == nil {
			return 0
		}
		p := screen.grab()
		im := image.NewRGBA(image.Rect(0, 0, p.width, p.height))
		for y := range p.height {
			for x := range p.width {
				c := p.at(x, y)
				r, g, b := uint8(c>>16), uint8(c>>8), uint8(c)
				im.SetRGBA(x, y, color.RGBA{r, g, b, 255})
				brightness += uint64(r) + uint64(g) + uint64(b)
			}
		}
		var file bytes.Buffer
		if err := png.Encode(&file, im); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shots, name+".png"), file.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return brightness
	}

	a := &app{t: t, dir: filepath.Join(t.TempDir(), "doom"), done: make(chan error, 1)}
	a.begin("", "try", "doom", "-v", "-dir", a.dir)
	for end := time.Now().Add(10 * time.Minute); time.Now().Before(end) && len(a.done) == 0; time.Sleep(100 * time.Millisecond) {
		if strings.Contains(strings.Join(a.snapshot(&a.log), "\n"), "change it while it runs") {
			break
		}
	}
	a.waitLog("change it while it runs")
	edits := regexp.MustCompile(`(?m)^ +(\S+):(\d+)  (.+)\n +- (.+)\n +\+ (.+)$`).FindAllStringSubmatch(strings.Join(a.snapshot(&a.log), "\n"), -1)
	if len(edits) < 2 {
		t.Fatalf("it suggests %q", edits)
	}
	var before uint64
	for end := time.Now().Add(time.Minute); screen != nil; time.Sleep(time.Second) {
		was := before
		if before = shoot("0 at the start"); before > 0 && before > was*98/100 && before < was*102/100 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the game shows no steady picture")
		}
	}
	for i, e := range edits {
		b, err := os.ReadFile(e[1])
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.SplitAfter(string(b), "\n")
		n, _ := strconv.Atoi(e[2])
		if !strings.Contains(lines[n-1], e[4]) {
			t.Fatalf("%s:%d is %q, not %q", e[1], n, lines[n-1], e[4])
		}
		lines[n-1] = strings.Replace(lines[n-1], e[4], e[5], 1)
		from := len(a.snapshot(&a.log))
		a.save(e[1], strings.Join(lines, ""))
		t.Log(e[3], a.waitLogFrom(from, "✓ patched"))
		time.Sleep(2 * time.Second)
		after := shoot(strconv.Itoa(i+1) + " " + e[3])
		if screen != nil && strings.Contains(e[3], "lights") && after < before*11/10 {
			t.Errorf("brightness %d, and %d before", after, before)
		}
	}
}
