package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFind(t *testing.T) {
	dir := t.TempDir()
	deep := filepath.Join(dir, "a", "b", "c")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if s, err := Find(deep); s != nil || err != nil {
		t.Fatalf("without a file: %v %v", s, err)
	}
	write(t, filepath.Join(dir, Name), `{"program": "far"}`)
	write(t, filepath.Join(dir, "a", Name), `{
  "program": "build/game", "args": ["-level", "2"],
  "build": "make", "compile_commands": "build", "log": "/tmp/x.log",
  "ignore": ["build"], "add_options": ["-Wno-error"], "drop_options": ["-Werror"],
  "generate": "make protos", "generate_from": ["protos"], "jobs": 3, "compile_limit": 0,
  "on_patch": "make check", "notify": true, "manual": true
}`)
	s, err := Find(deep)
	if err != nil {
		t.Fatal(err)
	}
	want := &Settings{Path: filepath.Join(dir, "a", Name), Program: "build/game", Args: []string{"-level", "2"}, Build: "make", CompileCommands: "build", Log: "/tmp/x.log",
		Ignore: []string{"build"}, AddOptions: []string{"-Wno-error"}, DropOptions: []string{"-Werror"}, Generate: "make protos", GenerateFrom: []string{"protos"}, Jobs: 3, CompileLimit: new(int), OnPatch: "make check", Notify: true, Manual: true}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("%+v, want %+v", s, want)
	}
	if got := s.In(s.CompileCommands); got != filepath.Join(dir, "a", "build") {
		t.Error(got)
	}
	if got := s.In(s.Log); got != "/tmp/x.log" {
		t.Error(got)
	}
}

func TestMistakes(t *testing.T) {
	for text, want := range map[string]string{
		"{\n  \"build\": \"make\",\n  \"biuld\": \"make\"\n}":       `:3: there is no setting "biuld", only program, args, and, exe, build, compile_commands, log, ignore, add_options, drop_options, generate, generate_from, jobs, compile_limit, on_patch, notify, manual`,
		"{\n  \"Build\": \"make\"}":                                 `:2: there is no setting "Build"`,
		"{\n\"build\": \"a\",\n\"build\": \"b\"}":                   `:3: "build" is there twice`,
		"{\n\"program\": [\"a\"]}":                                  `:2: "program" has to be a text`,
		"{\"args\":\n \"a\"}":                                       `:1: "args" has to be a list of texts`,
		"{\n\n\"jobs\": \"4\"}":                                     `:3: "jobs" has to be a whole number`,
		"{\n\"jobs\": 1.5}":                                         `:2: "jobs" has to be a whole number`,
		"{\n\"jobs\": 0}":                                           `:2: "jobs" has to be 1 or more`,
		"{\n\"compile_limit\": \"10m\"}":                            `:2: "compile_limit" has to be a whole number of seconds`,
		"{\n\"compile_limit\": -1}":                                 `:2: "compile_limit" has to be 0 or more, and 0 is no limit`,
		"{\n\"ignore\": [\"[a\"]}":                                  `:2: "ignore" can't have the pattern "[a"`,
		"{\n\"build\": \"make\"\n\"log\": \"x\"}":                   `:3: invalid character`,
		"{\n\"build\": \"make\"\n":                                  `:3: unexpected end`,
		"{\n\"notify\": \"yes\"}":                                   `:2: "notify" has to be true or false`,
		"[]":                                                        `:1: the settings have to be inside { }`,
		"":                                                          `:1: unexpected end`,
		`{"args": ["a"]}`:                                           `"args" needs "program" too`,
		`{"generate_from": ["a"]}`:                                  `"generate_from" needs "generate" too`,
		"{}\n{}":                                                    `:2: invalid character`,
		"{\"add_options\": [\n\"-Wno-error\",\n\"-O2\"]}":           `:3: "add_options" can't have -O2`,
		"{\"drop_options\": [\"-DNDEBUG\"]}":                        `can't have -DNDEBUG`,
		"{\"drop_options\": [\"-Wp,-DNDEBUG\"]}":                    `can't have -Wp,-DNDEBUG`,
		"{\"add_options\": [\"-Wl,-z,now\"]}":                       `can't have -Wl,-z,now`,
		"{\"add_options\": [\"-w -O2\", \"-Wall\"]}":                `can't have -w -O2`,
		"{\"add_options\": [\"-fshort-enums\"]}":                    `can't have -fshort-enums`,
		"{\"add_options\": [\"-fdiagnostics-color=always\\n-O2\"]}": `can't have -fdiagnostics-color`,
	} {
		s, err := parse("f", []byte(text))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v %v, want %s", text, s, err, want)
		}
	}
	for _, o := range []string{"-w", "-W", "-Wall", "-Werror", "-Wno-error", "-Werror=format=2", "-Wformat=2", "-pedantic", "-pedantic-errors", "-fcolor-diagnostics", "-fno-color-diagnostics", "-fdiagnostics-color=always", "-ferror-limit=5", "-fmax-errors=5", "-Qunused-arguments"} {
		if _, err := parse("f", []byte(`{"add_options": ["`+o+`"]}`)); err != nil {
			t.Error(err)
		}
	}
}

func TestOwner(t *testing.T) {
	const me, evil, friend = 1000, 1001, 1002
	for _, c := range []struct {
		file, folder uint32
		want         bool
	}{
		{me, me, true}, {0, me, true}, {friend, friend, true}, {evil, me, false}, {evil, 0, false},
	} {
		if got := trusted(c.file, c.folder, me); got != c.want {
			t.Errorf("a file of %d in a folder of %d: %v", c.file, c.folder, got)
		}
	}
	if os.Getuid() != 0 {
		return // only root can give files away
	}
	dir := t.TempDir()
	mine := filepath.Join(dir, "mine")
	write(t, filepath.Join(mine, "x"), "")
	write(t, filepath.Join(dir, "elsewhere"), "{}")
	planted := filepath.Join(dir, Name)
	check := func(what string) {
		t.Helper()
		if s, err := Find(mine); !errors.Is(err, ErrForeign) {
			t.Errorf("%s: %+v %v", what, s, err)
		}
		os.Remove(planted)
	}
	write(t, planted, "{}")
	os.Chown(planted, evil, evil)
	check("a file of another user")
	os.Symlink(filepath.Join(dir, "elsewhere"), planted)
	os.Lchown(planted, evil, evil)
	check("a link of another user")
}

func TestIgnored(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a[b] c*", "build")
	s := &Settings{Path: filepath.Join(dir, Name), Ignore: []string{"third_party", "*.pb.h", "gen/version.h", "src/old/", "out/*/x.h", "/opt/sdk", "../shared"}}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	linked := &Settings{Path: filepath.Join(link, Name), Ignore: s.Ignore}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		"main.cpp": false, "third_party/a/b.h": true, "src/third_party/b.h": true, "third_party.h": false,
		"a.pb.h": true, "src/a.pb.h": true, "a.pb.cc": false,
		"gen/version.h": true, "src/gen/version.h": false, "version.h": false,
		"src/old/x.c": true, "src/older/x.c": false, "out/debug/x.h": true, "out/debug/y.h": false,
		"/opt/sdk/include/a.h": true, "/opt/sdk2/a.h": false, "/usr/include/third_party/a.h": false,
		"../shared/a.h": true, "../other/a.h": false,
	} {
		abs := path
		if !filepath.IsAbs(path) {
			abs = filepath.Join(real, path)
		}
		if got := s.Ignored(abs); got != want {
			t.Errorf("%s: %v", path, got)
		}
		if got := linked.Ignored(abs); got != want {
			t.Errorf("%s through a link: %v", path, got)
		}
	}
	if (&Settings{Path: s.Path, Ignore: []string{"build"}}).Ignored(filepath.Join(real, "main.cpp")) {
		t.Error("a pattern reaches above the settings")
	}
}

func TestInputs(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"a.y", "sub/b.y", "protos/a.proto", "protos/v2/b.proto", "protos.txt", "c.c"} {
		write(t, filepath.Join(dir, f), "")
	}
	for from, want := range map[string]string{
		"*.y":            "a.y sub/b.y",
		"./*.y":          "a.y",
		"protos":         "protos/a.proto protos/v2/b.proto",
		"protos/*.proto": "protos/a.proto",
		"none/*":         "",
	} {
		s := &Settings{Path: filepath.Join(dir, Name), GenerateFrom: []string{from, from}}
		var got []string
		for _, f := range s.Inputs() {
			rel, _ := filepath.Rel(dir, f)
			got = append(got, rel)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %v, want %s", from, got, want)
		}
	}
}
