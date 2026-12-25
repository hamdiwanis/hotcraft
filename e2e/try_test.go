package e2e

import (
	"bufio"
	"bytes"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Runs with HOTCRAFT_TRY=DIR, where screenshots go if there are Xvfb and ImageMagick.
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
		if !screen {
			return 0
		}
		path := filepath.Join(shots, name+".png")
		if out, err := exec.Command("import", "-window", "root", path).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		im, err := png.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		for y := im.Bounds().Min.Y; y < im.Bounds().Max.Y; y++ {
			for x := im.Bounds().Min.X; x < im.Bounds().Max.X; x++ {
				r, g, b, _ := im.At(x, y).RGBA()
				brightness += uint64(r>>8 + g>>8 + b>>8)
			}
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
	for end := time.Now().Add(time.Minute); screen; time.Sleep(time.Second) {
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
		if screen && strings.Contains(e[3], "lights") && after < before*11/10 {
			t.Errorf("brightness %d, and %d before", after, before)
		}
	}
}

func display(t *testing.T) bool {
	if runtime.GOOS != "linux" || exec.Command("sh", "-c", "command -v Xvfb import").Run() != nil {
		return false
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	x := exec.Command("Xvfb", "-displayfd", "3", "-screen", "0", "800x600x24")
	x.ExtraFiles = []*os.File{w}
	var said bytes.Buffer
	x.Stdout, x.Stderr = &said, &said
	err = x.Start()
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- x.Wait() }()
	t.Cleanup(func() {
		select {
		case err := <-ended:
			t.Logf("Xvfb ended by itself (%v):\n%s", err, said.String())
		default:
			x.Process.Signal(os.Signal(sigterm))
			<-ended
		}
	})
	number, err := bufio.NewReader(r).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DISPLAY", ":"+strings.TrimSpace(number))
	t.Setenv("SDL_VIDEODRIVER", "x11")
	return true
}
