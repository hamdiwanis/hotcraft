package e2e

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func (a *app) in(args ...string) (string, int) {
	a.t.Helper()
	c := exec.Command(cmp.Or(a.bin, bin), args...)
	c.Dir, c.Env = a.dir, append(os.Environ(), a.env...)
	b, err := c.CombinedOutput()
	if c.ProcessState == nil {
		a.t.Fatal(err)
	}
	return string(b), c.ProcessState.ExitCode()
}

func (a *app) doctor(code int, texts ...string) {
	a.t.Helper()
	said, got := a.in("doctor", "-build", "sh build.sh", "--", "./app")
	if got != code {
		a.t.Errorf("exit status %d, want %d", got, code)
	}
	for _, s := range texts {
		if !strings.Contains(said, s) {
			a.t.Errorf("no %q", s)
		}
	}
	if a.t.Failed() {
		a.t.Fatal(said)
	}
}

func TestDoctor(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.doctor(0, "✓ the compiler", "✓ a small test program was patched while it ran", "✓ ./app is a program", "✓ the program's files compile the way hcc does it: 4 in")
	if said, code := a.in("doctor"); code != 0 || !strings.Contains(said, "that was only this computer") {
		t.Errorf("without a program: %d %s", code, said)
	}
	a.write("run.sh", "#!/bin/sh\n./app\n")
	if said, code := a.in("doctor", "-exe", "app", "--", "sh", "run.sh"); runtime.GOOS == "linux" && code != 0 || !strings.Contains(said, "✓ app is a program") {
		t.Errorf("started by a script: %d %s", code, said)
	}

	if runtime.GOOS == "linux" {
		a.env = []string{"HOTCRAFT_PAUSE=signals"}
		a.doctor(0, "✓ a small test program", "! hcc pauses threads with signals here")
		a.env = []string{"XDG_CACHE_HOME=/dev/null"}
		a.doctor(1, "✗ mkdir /dev/null", "Name another folder for hcc's cache in XDG_CACHE_HOME")
		a.env = nil
	}

	old := a.text("compile_commands.json")
	a.write("compile_commands.json", strings.Replace(old, `"main.cpp"`, `"-include","missing.h","main.cpp"`, 1))
	a.doctor(1, "✗ a file doesn't compile", "missing.h")
	os.Remove(filepath.Join(a.dir, "compile_commands.json"))
	a.env = []string{"XDG_CACHE_HOME=" + t.TempDir(), "HOME=" + t.TempDir()}
	a.doctor(0, "! hcc doesn't know yet how the program is compiled", "Start the program with hcc run once")
	a.env = nil
	a.write("compile_commands.json", old)

	a.write("app", "#!/bin/sh\n")
	a.doctor(1, "✗ ./app is a script", "Name the program that it starts with -exe")
	os.Remove(filepath.Join(a.dir, "app"))
	a.doctor(0, "! there is no ./app", "hcc run builds it first, with sh build.sh")
	for program, want := range map[string]string{"./app": "Build it first", "app": "If it is in this folder, write ./app", "./main.cpp": "Give hcc the program itself"} {
		if said, code := a.in("doctor", "--", program); code != 1 || !strings.Contains(said, want) {
			t.Errorf("%s: %d %s", program, code, said)
		}
	}
}

func TestDoctorOld(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.rewrite("main.cpp", `"v1"`, `"v2"`)
	a.outdate("main.cpp")
	old := " " + filepath.Join(a.dir, "main.cpp") + " was changed after ./app was built"
	if said, code := a.in("doctor", "--", "./app"); code != 1 || !strings.Contains(said, "✗"+old) || !strings.Contains(said, "Build it again") {
		t.Errorf("without a build command: %d %s", code, said)
	}
	a.doctor(0, "!"+old, "hcc run builds it first, with sh build.sh")
	a.startBuild()
	a.want(a.next(), "label", "v2")
	a.doctor(0, "✓ the program's files compile")
}

func TestDoctorNoexec(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := `mount -t tmpfs -o noexec none "$1" && XDG_CACHE_HOME="$1" exec "$2" doctor`
	out, err := exec.Command("unshare", "-rm", "sh", "-c", script, "sh", dir, bin).CombinedOutput()
	if !strings.Contains(string(out), "hcc ") {
		t.Skipf("no mounts here: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "Programs can't run in hcc's cache folder") {
		t.Errorf("%s", out)
	}
}

func TestDoctorBuilds(t *testing.T) {
	t.Parallel()
	options := func(o ...string) func(string) []string { return func(string) []string { return o } }
	t.Run("optimised", func(t *testing.T) {
		t.Parallel()
		buildWith(t, "app", options("-g", "-O2")).doctor(0, "! the program is built with -O2")
	})
	t.Run("merged", func(t *testing.T) {
		t.Parallel()
		a := build(t, "app")
		a.write("compile_commands.json", strings.ReplaceAll(a.text("compile_commands.json"), `"-O0"`, `"-O0","-flto"`))
		a.doctor(1, "✗ 4 of 4 files are built with -flto", "Build without -flto")
		a.write("compile_commands.json", strings.ReplaceAll(a.text("compile_commands.json"), `"-flto"`, `"-flto","-fno-lto"`))
		a.doctor(0, "✓ the program's files compile")
	})
	t.Run("without debug information", func(t *testing.T) {
		t.Parallel()
		a := buildWith(t, "app", options("-O0"))
		a.sh(env("CXX", "c++"), "-o", "app", "-pthread", "main.cpp.o", "other.cpp.o", "hot.cpp.o", "util.c.o")
		a.doctor(0, "! ./app has no debug information", "Build with -g, and without -flto\n")
		a.write("CMakeCache.txt", "# cache\nCMAKE_BUILD_TYPE:STRING=\n")
		a.doctor(0, "Switch to a debug build with cmake -DCMAKE_BUILD_TYPE=Debug")
	})
	t.Run("stripped", func(t *testing.T) {
		t.Parallel()
		a := build(t, "app")
		a.sh("strip", "app")
		a.doctor(1, "✗ ./app has no symbols", "Take -s and strip out of the build")
	})
	if runtime.GOOS != "linux" {
		return
	}
	t.Run("same names", func(t *testing.T) {
		t.Parallel()
		buildNames(t, "-g0", "one/calc.c", "main.c", "two/calc.c").doctor(0, "! saves of two/calc.c will be refused: the program has 2 source files called calc.c", "Build with -g.")
	})
	t.Run("static", func(t *testing.T) {
		t.Parallel()
		a := build(t, "app")
		a.sh(env("CXX", "c++"), "-g", "-static", "-o", "app", "-pthread", "main.cpp.o", "other.cpp.o", "hot.cpp.o", "util.c.o")
		a.doctor(1, "✗ ./app is statically linked", "Link it without -static")
	})
}

func TestReport(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.env = []string{"HOME=" + a.dir, "XDG_CACHE_HOME=" + filepath.Join(a.dir, "cache"), "CI_TOKEN=hunter2", "HOTCRAFT_FAST=off"}
	a.write("hotcraft.json", `{"program": "./app", "args": ["0", "level two"], "build": "sh build.sh"}`)
	a.cwd = a.dir
	a.begin("off", "run")
	a.waitLog("watching")
	a.edit("app.h", "int a, b;", "int a, b, c;")
	a.waitLog("● restarted")
	a.cmd.Process.Signal(os.Signal(sigterm))
	a.ends(143)

	said, code := a.in("report")
	report := a.text("hcc-report.txt")
	if code != 0 || !strings.Contains(said, "✓ wrote "+filepath.Join(a.dir, "hcc-report.txt")) || !strings.Contains(said, "nothing was sent") {
		t.Errorf("%d %s", code, said)
	}
	for _, want := range []string{"cc: ", "program: ./app 0 'level two'\nbuild: sh build.sh\n", `"args": ["0", "level two"]`, "✓ a small test program was patched", "~/hot.cpp and 2 more:\ncd ~ && ", " -g -O0 ", "hcc ● watching ", "the layout of Pair changed", "● restarted"} {
		if !strings.Contains(report, want) {
			t.Errorf("no %q", want)
		}
	}
	for _, private := range []string{"hunter2", "CI_TOKEN", "PATH=", a.dir} {
		if strings.Contains(report, private) {
			t.Errorf("%q is in it", private)
		}
	}
	if fi, err := os.Stat(filepath.Join(a.dir, "hcc-report.txt")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", fi, err)
	}

	a.write("run.sh", "./app\n")
	a.env = append(a.env, "HOTCRAFT_RESTART=build")
	a.in("report", "-exe", "./app", "-and", "./other --port 1", "--", "sh", "run.sh")
	report += a.text("hcc-report.txt")
	for _, want := range []string{"HOTCRAFT_RESTART=build\n", "program: sh run.sh\n", "\n-exe ~/app\n-and './other --port 1'\n", "there is no ./other\n"} {
		if !strings.Contains(report, want) {
			t.Errorf("no %q", want)
		}
	}
	if t.Failed() {
		t.Log(report)
	}
}

// shown returns the commands for a file.
func (a *app) shown(from int, file string) (out []string) {
	for _, c := range a.snapshot(&a.cc)[from:] {
		if strings.Contains(c, " -c "+file+" ") {
			out = append(out, strings.TrimPrefix(c, "hcc $ "))
		}
	}
	return out
}

func (a *app) runsCommands() {
	a.t.Helper()
	a.end()
	done := map[string]bool{}
	for _, c := range a.snapshot(&a.cc) {
		c = strings.TrimPrefix(c, "hcc $ ")
		if done[c] {
			continue
		}
		done[c] = true
		if out, code := a.shell(c); code != 0 || strings.Contains(c, "/hotcraft-") {
			a.t.Errorf("%s\n%d %s", c, code, out)
		}
	}
}

func TestShowsCommands(t *testing.T) {
	t.Parallel()
	a := startMode(t, "app", "off")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.waitLogNote("compiled every file once")
	for _, f := range []string{"hot.cpp", "main.cpp", "other.cpp", "util.c"} {
		if len(a.shown(0, f)) == 0 {
			t.Errorf("no command for %s", f)
		}
	}
	from := len(a.snapshot(&a.cc))
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")
	cc := a.shown(from, "main.cpp")
	if len(a.snapshot(&a.cc)) != from+1 || len(cc) != 1 || !strings.HasPrefix(cc[0], "cd "+a.dir+" && ") || !strings.Contains(cc[0], " -std=c++17 -g -O0 ") {
		t.Errorf("commands: %q", a.snapshot(&a.cc)[from:])
	}
	a.runsCommands()
}

func TestShowsOddCommands(t *testing.T) {
	t.Parallel()
	a := buildOdd(t)
	a.start("off", nil)
	a.waitLogNote("compiled every file once")
	for f := range oddFiles {
		if strings.HasSuffix(f, ".c") && len(a.shown(0, f)) == 0 {
			t.Errorf("no command for %s", f)
		}
	}
	a.runsCommands()
}
