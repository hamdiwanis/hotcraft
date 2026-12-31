package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The test's own binary is hcc for those that call hcc.
func TestMain(m *testing.M) {
	if os.Getenv("HCC_TEST_RUN") != "" {
		os.Unsetenv("HCC_TEST_RUN")
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// hcc runs hcc in an empty folder.
func hcc(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	return hccIn(t, t.TempDir(), args...)
}

func hccIn(t *testing.T, dir string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var out, bad strings.Builder
	cmd := exec.Command(self, args...)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), "HCC_TEST_RUN=1", "XDG_CACHE_HOME="+t.TempDir())
	cmd.Stdout, cmd.Stderr = &out, &bad
	if err := cmd.Run(); err != nil && !errors.As(err, new(*exec.ExitError)) {
		t.Fatal(err)
	}
	return out.String(), bad.String(), cmd.ProcessState.ExitCode()
}

func TestHelp(t *testing.T) {
	glued := regexp.MustCompile(`^  -\S+ [A-Z]+[a-z]`)
	asked := func(args ...string) string {
		t.Helper()
		out, bad, code := hcc(t, args...)
		if code != 0 || bad != "" || out == "" {
			t.Errorf("%v: status %d, %q on standard error, %d bytes on standard output", args, code, bad, len(out))
		}
		return out
	}
	short := asked()
	if n := strings.Count(short, "\n"); n > 32 || !strings.Contains(short, "hcc run -build ") {
		t.Errorf("%d lines:\n%s", n, short)
	}
	for _, a := range []string{"help", "-h", "--help"} {
		if got := asked(a); got != short {
			t.Errorf("hcc %s says something else:\n%s", a, got)
		}
	}
	for _, g := range help {
		for _, c := range g.commands {
			page := asked("help", c.name)
			if same := asked(c.name, "-h"); same != page {
				t.Errorf("hcc %s -h says something else:\n%s", c.name, same)
			}
			if !strings.HasPrefix(page, "hcc "+c.name) || !strings.Contains(short, "\n  "+c.name+" ") {
				t.Errorf("%s:\n%s", c.name, page)
			}
			for _, l := range strings.Split(page+short, "\n") {
				if len(l) > 80 && !strings.Contains(programs(), l) || strings.TrimRight(l, " ") != l || glued.MatchString(l) {
					t.Errorf("%s: %q", c.name, l)
				}
			}
		}
	}
	if doctor := asked("help", "doctor"); !strings.Contains(doctor, "-build CMD") || strings.Contains(asked("help", "attach"), "-build CMD") {
		t.Errorf("not the options of each command: %s", doctor)
	}
}

func TestMistakes(t *testing.T) {
	for _, c := range []struct{ args, says string }{
		{"statsu", `there is no command "statsu"; hcc help lists them`},
		{"help statsu", `there is no command "statsu"; hcc help lists them`},
		{"-v run", "the command comes first, and then its options, such as hcc run -v; hcc help lists the commands"},
		{"run -buid x -- ./app", "hcc run has no option -buid; hcc help run shows what it has"},
		{"run -build", "-build needs a value; hcc help run shows which"},
		{"run", `which program? hcc run -build CMD -- ./app, or "program" in hotcraft.json`},
		{"restart foo", `hcc restart takes no "foo"`},
		{"mcp foo", `hcc mcp takes no "foo"`},
		{"version foo", `hcc version takes no "foo"`},
		{"status -pid x", `invalid value "x" for flag -pid: parse error`},
		{"attach", "which program? Give its process number: hcc attach PID"},
		{"attach foo", `"foo" isn't a process number`},
		{"attach 1 -p x", "hcc attach takes one process number, and options only before it"},
		{"deoptimize", "which file? hcc deoptimize FILE"},
		{"test", "which test? hcc test FILE"},
		{"test a.cpp -n", `"-n" is after the test: hcc's options come before it, and the test's own after --`},
		{"ran -seconds -1", "-seconds can't be less than 0"},
		{"try nothing", `hcc doesn't know a program "nothing"; hcc try lists those it does`},
		{"try -v", "which program? hcc try NAME, and then the options; hcc try lists the names"},
	} {
		if out, bad, code := hcc(t, strings.Fields(c.args)...); code != 2 || out != "" || bad != "hcc ✗ "+c.says+"\n" {
			t.Errorf("hcc %s: status %d, said %q%q", c.args, code, out, bad)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hotcraft.json"), []byte(`{"notify": false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, bad, code := hccIn(t, dir, "run"); code != 2 || !strings.HasPrefix(bad, "hcc ✗ which program?") {
		t.Errorf("settings without a program: status %d, %q", code, bad)
	}
}

func TestNoProgram(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("app", "#!/bin/sh\n", 0o700)
	write("main.c", "", 0o600)
	fails := func(want string, args ...string) {
		t.Helper()
		if _, bad, code := hccIn(t, dir, append([]string{"run"}, args...)...); code != 1 || !strings.HasSuffix(bad, "hcc ✗ "+want+"\n") {
			t.Errorf("%q: status %d, want %q: %s", args, code, want, bad)
		}
	}
	fails("there is no command app; did you mean ./app?", "app")
	fails("there is no program ./nope. Build it first, or give hcc the command for that with -build", "./nope")
	fails("there is no program ./nope; does the build make it under another name?", "-build", "true", "./nope")
	fails("main.c is a source file. Give hcc the program that is built from it", "main.c")
	fails("./main.c is a source file. Give hcc the program that is built from it", "./main.c")

	fails("./app is a script. Name the program that it starts with -exe", "--", "./app", "-exe", "x")
	fails("./app is a script. Name the program that it starts with -exe.\n      -exe comes after ./app here, so that got it. Put it before", "./app", "-exe", "x")
	fails("there is no program ./nope. Build it first, or give hcc the command for that with -build.\n      -build comes after ./nope here, so that got it. Put it before", "./nope", "-build=make")
	fails("there is no program ./nope. Build it first, or give hcc the command for that with -build", "./nope", "--", "-build", "make")

	write("hotcraft.json", `{"program": "./calc 1 2"}`, 0o600)
	fails(`there is no program ./calc 1 2. In hotcraft.json, its arguments go into "args"`)
}
