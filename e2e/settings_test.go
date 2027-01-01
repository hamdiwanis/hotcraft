package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type settings map[string]any

func (a *app) configured(s settings) {
	a.t.Helper()
	s["program"], s["compile_commands"] = "./app", "."
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		a.t.Fatal(err)
	}
	a.write("hotcraft.json", string(b))
	a.cwd = filepath.Join(a.dir, "some", "folder")
	if err := os.MkdirAll(a.cwd, 0o755); err != nil {
		a.t.Fatal(err)
	}
	a.begin(os.Getenv("HOTCRAFT_FAST"), "run", "-v")
	a.waitLog("watching")
	a.next()
}

func (a *app) text(name string) string {
	b, _ := os.ReadFile(filepath.Join(a.dir, name))
	return string(b)
}

func TestSettings(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "app", func(name string) []string {
		return append([]string{"-g", "-O0"}, map[string][]string{
			"util.c":    {"-Werror=unused-function"},
			"other.cpp": {"-Wunused-variable", "-Werror"},
		}[name]...)
	})
	a.configured(settings{"args": []string{"0", "a b"}, "exe": "app", "build": "sh build.sh", "add_options": []string{"-Wno-unused-function"}, "drop_options": []string{"-Werror"}})
	a.waitLog("from " + filepath.Join(a.dir, "hotcraft.json"))
	a.waitLog("      program: ./app 0 'a b'")
	a.waitLog("      build: sh build.sh")
	a.says("status", filepath.Join(a.dir, "app")+" 0 a b")
	first := a.next()

	a.patched(a.edit("util.c", "const char *c_name(void) {", "static int spare(void) { return 1; }\nconst char *c_name(void) {", `"c1"`, `"c2"`), "c_name")
	a.patched(a.edit("other.cpp", "return scale(7);", "int spare = 1; return scale(7) + 1;"), "other_scaled()")
	now := a.next()
	a.want(now, "scaled", "8", "pid", first["pid"])
	if !strings.HasSuffix(now["c"], "/c2") {
		t.Errorf("c=%s", now["c"])
	}

	a.edit("other.cpp", "int spare = 1; ", "")
	a.edit("util.c", "static int spare(void) { return 1; }\n", "")
	a.restarted(first, "app.h", "int a, b;", "int a, b, c;")
	from := len(a.snapshot(&a.log))
	a.save(filepath.Join(a.dir, "hotcraft.json"), strings.Replace(a.text("hotcraft.json"), `"a b"`, `"c"`, 1))
	a.waitLogFrom(from, "! hotcraft.json changed, and hcc only reads it when it starts")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	if said := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Contains(said, "not part of") {
		t.Errorf("a change of the settings: %s", said)
	}
}

func TestIgnore(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.configured(settings{"ignore": []string{"*.h"}})
	from := a.settled()
	header := filepath.Join(a.dir, "app.h")
	a.save(header, strings.Replace(a.text("app.h"), "x * 1", "x * 2", 1))
	time.Sleep(wait() / 30)
	if said := a.snapshot(&a.log)[from:]; len(said) > 0 {
		t.Errorf("an ignored file got a reaction: %s", said)
	}
	a.patched(a.edit("other.cpp", "return scale(7);", "return scale(7) + 1;"), "other_scaled()", "scale(int)")
	a.want(a.next(), "scaled", "15")

	a.save(header, strings.Replace(a.text("app.h"), "int a, b;", "int a, b, c;", 1))
	if said := a.edit("main.cpp", `"v1"`, `"v2"`); !strings.Contains(said, "the layout of Pair changed") {
		t.Errorf("not refused: %s", said)
	}
}

func TestGenerate(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	label := filepath.Join(a.dir, "labels", "label.txt")
	if err := os.Mkdir(filepath.Dir(label), 0o755); err != nil {
		t.Fatal(err)
	}
	a.write("labels/label.txt", "g1\n")
	a.write("gen.sh", `set -e
echo run >> runs
[ ! -e broken ] || { touch app.h; echo "labels/label.txt:1:2: error: a bad label"; exit 3; }
cp labels/label.txt copy
[ ! -e slow ] || { rm slow; touch reading; sleep 1; }
sed 's/.*/"&"/' copy > new.inc
cmp -s new.inc label.inc || mv new.inc label.inc
`)
	a.sh("sh", "gen.sh")
	a.configured(settings{"generate": "sh gen.sh", "generate_from": []string{"labels/*.txt"}})
	first := a.next()
	a.patched(a.edit("main.cpp", `return "v1";`, "return\n#include \"label.inc\"\n;"), "label()")
	if n := strings.Count(a.text("runs"), "run"); n != 1 {
		t.Errorf("the command ran %d times", n)
	}
	next := a.watch()
	a.edit("labels/label.txt", "g1", "g2")
	if e := next("patched"); strings.Join(e.Functions, " ") != "label()" {
		t.Errorf("event %+v", e)
	}
	a.want(a.next(), "label", "g2", "pid", first["pid"])
	a.edit("labels/label.txt", "g2\n", "g2\n\n")
	next("unchanged")
	a.waitLog("· no function changed")

	a.touch("broken")
	if said := a.edit("labels/label.txt", "g2\n\n", "g3\n"); !strings.Contains(said, "the generate command failed (exit status 3)") {
		t.Errorf("said %s", said)
	}
	if e := next("compile_error"); len(e.Errors) != 1 || e.Errors[0].File != label || e.Errors[0].Line != 1 {
		t.Errorf("event %+v", e)
	}
	a.want(a.next(), "label", "g2", "pid", first["pid"])
	a.edit("main.cpp", "return x * 2;", "return x * 3;")
	next("compile_error")
	runs := a.text("runs")
	time.Sleep(wait() / 30)
	if a.text("runs") != runs {
		t.Error("the command runs without a save")
	}
	os.Remove(filepath.Join(a.dir, "broken"))
	a.edit("other.cpp", "return scale(7);", "return scale(7) + 1;")
	next("patched")
	a.want(a.next(), "label", "g3", "scaled", "8", "twice", "15")

	a.touch("slow")
	a.save(label, "g4\n")
	a.poll("the command to read", func() bool {
		_, err := os.Stat(filepath.Join(a.dir, "reading"))
		return err == nil
	})
	a.save(label, "g5\n")
	next("patched")
	a.want(a.next(), "label", "g5", "pid", first["pid"])
}

func TestGenerateFromHeader(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.configured(settings{"generate": "true", "generate_from": []string{"app.h"}})
	a.edit("app.h", "x * 1", "x * 2")
	a.waitLog("✓ patched scale(int)")
	a.want(a.next(), "scaled", "14")
	a.edit("app.h", "int a, b;", "int a, b, c;")
	a.waitLog("the layout of Pair changed")
}

func TestSettingsFirstBuild(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.write("label.txt", "g1\n")
	a.write("build.sh", strings.Replace(a.text("build.sh"), "\n[ ! -e slow", `
sleep 0.1; echo >> app.h
[ -e built ] || echo g2 > label.txt
touch built
[ ! -e slow`, 1))
	a.configured(settings{"build": "sh build.sh", "ignore": []string{"app.h"}, "generate": "true", "generate_from": []string{"label.txt"}})
	said := strings.Join(a.snapshot(&a.log), "\n")
	if strings.Count(said, "a file was saved during the build") != 1 || strings.Contains(said, "during every build") {
		t.Error(said)
	}
}

func TestJobs(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.write("one.sh", "mkdir \"$0.busy\" || echo twice >> \"$0.log\"\nsleep 0.1\n\"$@\"\ncode=$?\nrmdir \"$0.busy\"\nexit $code\n")
	db := strings.ReplaceAll(a.text("compile_commands.json"), `"arguments":[`, `"arguments":["sh","`+filepath.Join(a.dir, "one.sh")+`",`)
	a.write("compile_commands.json", db)
	a.env = append(a.env, "HOTCRAFT_FAST=off")
	a.configured(settings{"jobs": 1})
	if twice := a.text("one.sh.log"); twice != "" {
		t.Error("two compiles at once")
	}
}

func TestSettingsLog(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.write("hotcraft.json", "{\n  \"program\": \"./app\",\n  \"compile_commands\": \".\",\n  \"log\": \"hcc.log\"\n}")
	a.cwd = a.dir
	a.begin("off", "run")
	a.next()
	a.poll("the log", func() bool { return strings.Contains(a.text("hcc.log"), "watching") })
}

func TestSettingsMistake(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.write("hotcraft.json", "{\n  \"program\": \"./app\",\n  \"complie_commands\": \".\"\n}")
	a.cwd = a.dir
	a.begin("off", "run")
	a.ends(1)
	if said := strings.Join(a.snapshot(&a.log), "\n"); !strings.Contains(said, a.dir+`/hotcraft.json:3: there is no setting "complie_commands"`) {
		t.Error(said)
	}
}
