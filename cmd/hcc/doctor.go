package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/child"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// It starts neither the program nor its build.
type doctor struct {
	*runner
	bad int
}

func (d *doctor) good(format string, args ...any) { say("✓", format, args...) }

func (d *doctor) doubt(fix, format string, args ...any) {
	say("!", "%s\n%s", fmt.Sprintf(format, args...), fix)
}

func (d *doctor) wrong(fix, format string, args ...any) {
	d.bad++
	say("✗", "%s", strings.TrimSpace(fmt.Sprintf(format, args...)+"\n"+fix))
}

func (d *doctor) examine() int {
	d.computer()
	if len(d.args) == 0 {
		say("·", "that was only this computer. To check a program too, give hcc doctor what you give hcc run")
	} else if exe := d.program(); exe != "" {
		d.commands(exe)
	}
	if d.bad > 0 {
		return 1
	}
	return 0
}

func (d *doctor) computer() {
	lib := ""
	err := d.during(func(ctx context.Context) (err error) {
		lib, err = agent.Library(ctx)
		return err
	})
	if err != nil {
		d.wrong("hcc can't start a program without that library", "%v", err)
		return
	}
	cc := cmp.Or(os.Getenv("CC"), "cc")
	d.good("the compiler %s works: %s", cc, says(cc, "--version"))
	signals := ""
	err = d.during(func(ctx context.Context) (err error) {
		signals, err = rehearse(ctx, cc, filepath.Dir(lib))
		return err
	})
	if err != nil {
		fix := "Something on this computer keeps hcc from changing a program: often a container or a security setting"
		if errors.Is(err, fs.ErrPermission) {
			fix = "Programs can't run in hcc's cache folder, most likely because it is mounted with noexec. Name another one in XDG_CACHE_HOME"
		}
		d.wrong(fix, "a small test program couldn't be patched: %v", err)
		return
	}
	d.good("a small test program was patched while it ran")
	if signals != "" {
		d.doubt(allowPtrace(), "hcc pauses threads with signals here (%s). It works, but after a patch, waiting calls such as poll may return early", signals)
	}
}

func allowPtrace() string {
	b, _ := os.ReadFile("/proc/sys/kernel/yama/ptrace_scope")
	if scope := strings.TrimSpace(string(b)); scope == "2" || scope == "3" {
		return "Allow ptrace for child processes: sudo sysctl kernel.yama.ptrace_scope=1"
	}
	return "In a container, allow ptrace: docker run --cap-add SYS_PTRACE"
}

// It makes a file once its first function was patched.
const rehearsal = `#include <stdio.h>
#include <unistd.h>
static int patched(void) { return 0; }
int main(int argc, char **argv) {
	alarm(60);
	while (!patched()) usleep(1000);
	fclose(fopen(argv[argc - 1], "w"));
	for (;;) pause();
}
`

// signals is why the threads were paused with signals, if they were.
func rehearse(ctx context.Context, cc, cache string) (signals string, err error) {
	dir, err := os.MkdirTemp(cache, "doctor-") // programs can't run in some temporary folders
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return "", err
	}
	source, exe := filepath.Join(dir, "test.c"), filepath.Join(dir, "test")
	command := []string{cc, "-g", "-O0", "-c", source, "-o", exe + ".o"}
	db, _ := json.Marshal([]map[string]any{{"directory": dir, "file": source, "arguments": command}})
	if err := errors.Join(os.WriteFile(source, []byte(rehearsal), 0o600), os.WriteFile(filepath.Join(dir, "compile_commands.json"), db, 0o600)); err != nil {
		return "", err
	}
	for _, c := range [][]string{command, {cc, "-g", exe + ".o", "-o", exe}} {
		if out, err := child.Output(ctx, child.Alone(exec.Command(c[0], c[1:]...))); err != nil {
			return "", fmt.Errorf("%w\n%s", err, tail(out, 20))
		}
	}
	s, err := session.Prepare(ctx, dir, exe, session.Settings{})
	if err != nil {
		return "", err
	}
	defer s.Close()
	proof := exe + ".patched"
	if err := s.Start(ctx, []string{exe, proof}); err != nil {
		return "", err
	}
	defer func() { s.Cmd.Process.Kill(); <-s.Done }()
	if err := os.WriteFile(source, []byte(strings.Replace(rehearsal, "return 0;", "return 1;", 1)), 0o600); err != nil {
		return "", err
	}
	res, err := s.Patch(ctx, map[string]bool{source: true}, nil)
	if err != nil {
		return "", err
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && ctx.Err() == nil; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(proof); err == nil {
			return res.Signals, nil
		}
	}
	return "", errors.New("it went on with its old code")
}

// during ends hcc with a signal, and all that work has started.
func (d *doctor) during(work func(ctx context.Context) error) error {
	if d.term == nil {
		d.listen()
	}
	return d.unlessEnded(d.runner.during(nil, work))
}

func (d *doctor) unlessEnded(err error) error {
	if e := (ended{}); errors.As(err, &e) {
		os.Exit(e.code)
	}
	return err
}

// It returns "" if there is no point in looking any further.
func (d *doctor) program() string {
	name := d.args[0]
	exe, err := exec.LookPath(name)
	if err == nil && d.exe != "" {
		if by := shielded(exe); by != "" {
			d.wrong(unshield, "macOS doesn't let %s pass hotcraft on to what it starts", by)
		}
		name, exe = d.exe, d.exe
		_, err = os.Stat(exe)
	}
	switch {
	case err == nil:
	case errors.Is(err, exec.ErrNotFound):
		d.wrong("If it is in this folder, write ./"+name, "there is no program %s in the folders of PATH", name)
		return ""
	case errors.Is(err, fs.ErrNotExist):
		d.unbuilt("Build it first", "there is no "+name)
		return ""
	default:
		d.wrong("Give hcc the program itself", "%v", err)
		return ""
	}
	f, err := image.Look(exe)
	switch {
	case err != nil:
		d.wrong("Give hcc the program itself", "%v", err)
	case f.Script != "":
		d.wrong("Name the program that it starts with -exe", "%s is a script", name)
	case f.Foreign != "":
		d.wrong("Build it for "+runtime.GOARCH+" alone", "%s is built for %s", name, f.Foreign)
	case f.Static:
		d.wrong("Link it without -static", "%s is statically linked, so hcc can't load its library into it", name)
	case f.Setuid:
		d.wrong("Take that away from the debug build with chmod ug-s, and start it as the user it needs", "%s runs as another user than the one who starts it, and the system loads no library into such a program", name)
	case f.Stripped:
		d.wrong("Take -s and strip out of the build, and link it again", "%s has no symbols, so hcc can't find its functions", name)
	case locked(exe):
		d.wrong("Sign the debug build without it, for example with codesign -f -s - "+name+". In Xcode, turn Hardened Runtime off for Debug", "%s is signed with the hardened runtime, and macOS then keeps hcc's library out", name)
	default:
		if f.Bare {
			db := cmp.Or(d.db, filepath.Dir(exe))
			d.doubt(debugBuild(db, &session.Unfit{Lost: []string{name}}), "%s has no debug information. hcc then can't tell files with the same name apart, and debuggers show little", name)
		} else {
			d.good("%s is a program that hcc can load its library into", name)
		}
		return exe
	}
	return ""
}

func locked(exe string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	out, _ := exec.Command("codesign", "-d", "-v", "--entitlements", "-", exe).CombinedOutput()
	return hardened(string(out))
}

func hardened(signature string) bool {
	for l := range strings.Lines(signature) {
		if strings.Contains(l, "flags=") && strings.Contains(l, "runtime") {
			return !strings.Contains(signature, "com.apple.security.cs.allow-dyld-environment-variables") ||
				!strings.Contains(signature, "com.apple.security.cs.disable-library-validation")
		}
	}
	return false
}

func (d *doctor) commands(exe string) {
	d.exe = exe
	if d.command != "" {
		if err := d.unlessEnded(d.record()); err != nil {
			d.wrong("hcc needs a folder for what it learns from the build", "%v", err)
			return
		}
	}
	d.findCommands()
	if d.rec != nil {
		if _, err := os.Stat(d.rec.Path); errors.Is(err, fs.ErrNotExist) {
			d.doubt("Start the program with hcc run once. It learns the commands while the build runs", "hcc doesn't know yet how the program is compiled")
			return
		}
	}
	t := time.Now()
	var s *session.Session
	err := d.during(func(ctx context.Context) (err error) {
		if s, err = session.Prepare(ctx, d.db, exe, d.choices()); err != nil {
			return err
		}
		defer s.Until(ctx)()
		return s.Learn()
	})
	if s != nil {
		defer s.Close()
	}
	var ce *session.CompileError
	var old *session.Outdated
	var re *link.Restart
	switch {
	case errors.As(err, &ce):
		d.wrong("hcc compiles in the same way as the build, except for a few options. -v shows them. Does the build itself work? Is compile_commands.json up to date?", "a file doesn't compile\n%s", ce.Output)
		return
	case errors.As(err, &old):
		d.unbuilt("Build it again", fmt.Sprintf("%s was changed after %s was built", old.Files[0], old.Program))
		return
	case errors.As(err, &re):
		d.unbuilt("Build it again", re.Reasons[0])
		return
	case err != nil:
		d.wrong("", "%v", d.advise(err))
		return
	}
	d.s = s
	all := s.Commands()
	d.good("the program's files compile the way hcc does it: %d in %.1fs", len(all), time.Since(t).Seconds())
	d.warn()
	merged := 0
	for _, e := range all {
		lto := false
		for _, a := range e.Args {
			lto = a != "-fno-lto" && (lto || a == "-flto" || strings.HasPrefix(a, "-flto="))
		}
		if lto {
			merged++
		}
	}
	if merged > 0 {
		d.wrong("Build without -flto", "%d of %d files are built with -flto. The linker may then merge functions, and hcc can't find them all", merged, len(all))
	}
	unsure := s.Unsure()
	for _, f := range slices.Sorted(maps.Keys(unsure)) {
		fix := "Build with -g. If that doesn't help, give the files different names, or build each only once"
		if strings.HasSuffix(unsure[f], "in compile_commands.json gives") {
			fix = "Build the program again. If that doesn't help, compile_commands.json has other options than the build"
		} else if strings.HasSuffix(unsure[f], " at all") {
			fix = "Build with -g, and without -gsplit-dwarf. Then hcc can tell"
		}
		d.doubt(fix, "saves of %s will be refused: %s", here(f), unsure[f])
	}
}

func (d *doctor) unbuilt(fix, text string) {
	if d.command == "" {
		d.wrong(fix, "%s", text)
	} else {
		d.doubt("hcc run builds it first, with "+d.command+". Before that, the doctor can't check how the files compile", "%s", text)
	}
}

func says(name string, args ...string) string {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		return err.Error()
	}
	l, _, _ := bytes.Cut(bytes.TrimSpace(out), []byte("\n"))
	return string(l)
}
