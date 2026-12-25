package e2e

import (
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// page returns the sections of a page of the manual, by title.
func page(t *testing.T, name string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "docs", name))
	if err != nil {
		t.Fatal(err)
	}
	sections := map[string]string{}
	for s := range strings.SplitSeq(string(b), "\n## ") {
		title, text, _ := strings.Cut(s, "\n")
		sections[title] = text
	}
	return sections
}

func block(t *testing.T, language, section string) string {
	t.Helper()
	_, rest, _ := strings.Cut(section, "\n```"+language+"\n")
	code, _, ok := strings.Cut(rest, "\n```\n")
	if !ok {
		t.Fatalf("no %s in: %s", language, section)
	}
	return code
}

// setUp runs the first commands in a section, up to the one of hcc. That one
// it returns in words.
func (a *app) setUp(section string) []string {
	a.t.Helper()
	before, line, ok := strings.Cut("\n"+block(a.t, "bash", section), "\nhcc ")
	if !ok {
		a.t.Fatalf("no hcc in: %s", section)
	}
	if out, code := a.shell(before); code != 0 {
		a.t.Fatal(out)
	}
	words, code := a.shell("printf '%s\\n' " + line)
	if code != 0 {
		a.t.Fatal(words)
	}
	return strings.Split(strings.TrimSpace(words), "\n")
}

func (a *app) shell(script string) (string, int) {
	a.t.Helper()
	c := exec.Command("sh", "-ec", script)
	c.Dir, c.Env = a.dir, append(os.Environ(), a.env...)
	out, err := c.CombinedOutput()
	if c.ProcessState == nil {
		a.t.Fatal(err)
	}
	return string(out), c.ProcessState.ExitCode()
}

func (a *app) follows(section string) {
	a.t.Helper()
	a.done = make(chan error, 1)
	a.begin(os.Getenv("HOTCRAFT_FAST"), a.setUp(section)...)
	a.mode = ""
	a.waitLog("● watching")
}

func TestGettingStarted(t *testing.T) {
	t.Parallel()
	a := project(t, "setup")
	section := page(t, "start.md")["See it work"]
	if err := os.WriteFile(filepath.Join(a.dir, "main.c"), []byte(block(t, "c", section)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.follows(section)
	a.patched(a.edit("main.c", "hello", "goodbye"), "step")
}

func TestBuildSystems(t *testing.T) {
	t.Parallel()
	needs := map[string][]string{
		"CMake with Ninja": {"cmake", "ninja"},
		"CMake with Make":  {"cmake", "make"},
		"Makefile":         {"make"},
		"Meson":            {"meson", "ninja"},
		"Your own script":  nil,
		"Bazel":            {"bazel", "jq"},
	}
	for title, section := range page(t, "build-systems.md") {
		if !strings.Contains(section, "```bash") {
			continue
		}
		t.Run(title, func(t *testing.T) {
			t.Parallel()
			tools, ok := needs[title]
			if !ok {
				t.Fatal("no test for this section")
			}
			for _, tool := range tools {
				if _, err := exec.LookPath(tool); err != nil {
					t.Skip(err)
				}
			}
			a := project(t, "setup")
			a.follows(section)
			before := a.next()
			a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "step()")
			a.patched(a.edit("part.h", "x * 2", "x * 3"), "twice()")
			after := a.next()
			a.want(after, "label", "v2", "sum", "9", "pid", before["pid"])
			a.edit("part.h", "int a, b;", "int a, b, c;")
			a.waitLog("the layout of Pair changed")
			a.waitLog("● restarted")
			a.want(a.next(), "label", "v2", "sum", "9")
			if title == "CMake with Ninja" {
				if out, code := a.shell("cmake --build build"); code != 0 {
					t.Fatal(out)
				}
				if said, code := a.in(a.setUp(page(t, "containers.md")["CI"])...); code != 0 {
					t.Error(said)
				}
			}
		})
	}
}

var recipeChange = regexp.MustCompile("(?m)^\\| `([^`]+)` \\| `([^`]+)` → `([^`]+)` \\| `([^`]+)` \\|")

// The first change of each recipe makes the background #802040.
func TestRecipes(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "docs", "recipes.md"))
	if err != nil {
		t.Fatal(err)
	}
	intro, _, _ := strings.Cut(string(b), "\n## ")
	for title, text := range page(t, "recipes.md") {
		_, folder, ok := strings.Cut(text, "(../examples/")
		if folder, _, _ = strings.Cut(folder, ")"); !ok {
			continue
		}
		t.Run(folder, func(t *testing.T) {
			needs := map[string]string{"sdl3": "sdl3", "imgui": "glfw3", "qt": "Qt6Widgets", "gtk": "gtk4"}[folder]
			if needs != "" && exec.Command("pkg-config", "--exists", needs).Run() != nil {
				t.Skipf("%s is not installed", needs)
			}
			if (folder == "raylib" || folder == "imgui") && os.Getenv("HOTCRAFT_TRY") == "" {
				t.Skip("HOTCRAFT_TRY is not set: it downloads the library")
			}
			screen := display(t)
			for k, v := range map[string]string{"SDL_RENDER_DRIVER": "software", "LIBGL_ALWAYS_SOFTWARE": "1", "GSK_RENDERER": "cairo", "QT_QPA_PLATFORM": "xcb"} {
				if screen {
					t.Setenv(k, v)
				}
			}
			a := project(t, filepath.Join("..", "..", "examples", folder))
			a.follows(intro)
			changes := recipeChange.FindAllStringSubmatch(text, -1)
			if len(changes) != 3 {
				t.Errorf("%s has %d changes", title, len(changes))
			}
			for i, c := range changes {
				from := len(a.snapshot(&a.log))
				a.edit(c[1], c[2], c[3])
				a.waitLogFrom(from, c[4])
				if i == 0 && screen {
					a.poll("the new background", func() bool { return shown(t, 0x80, 0x20, 0x40) > 50000 })
				}
				if strings.Contains(c[4], "layout") || strings.Contains(c[4], "can't go on") {
					a.waitLogFrom(from, "● restarted")
				}
			}
		})
	}
}

// shown counts the pixels of a colour on the screen.
func shown(t *testing.T, r, g, b uint32) (n int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "screen.png")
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
	for y := range im.Bounds().Dy() {
		for x := range im.Bounds().Dx() {
			if cr, cg, cb, _ := im.At(x, y).RGBA(); cr>>8 == r && cg>>8 == g && cb>>8 == b {
				n++
			}
		}
	}
	return n
}
