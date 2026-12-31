package try

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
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

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func sh(t *testing.T, dir, script string) string {
	t.Helper()
	cmd := exec.Command("sh", "-ec", script)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return strings.TrimSpace(string(out))
}

func zipped(t *testing.T, files ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for i := 0; i < len(files); i += 2 {
		w, err := z.Create(files[i])
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(files[i+1]))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func serve(t *testing.T, data []byte, files ...string) archive {
	t.Helper()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	t.Cleanup(s.Close)
	was := client
	client = s.Client()
	t.Cleanup(func() { client = was })
	return archive{dir: "data", url: s.URL + "/data.zip", size: int64(len(data)), sha256: fmt.Sprintf("%x", sha256.Sum256(data)), files: files}
}

func program(t *testing.T) *Program {
	t.Helper()
	if _, err := exec.LookPath("cmake"); err != nil {
		t.Skip("CMake is not installed")
	}
	repo := t.TempDir()
	write(t, filepath.Join(repo, "CMakeLists.txt"), `cmake_minimum_required(VERSION 3.7.2)
project(demo LANGUAGES C)
add_executable(demo a/main.c)
add_executable(other b/main.c)
`)
	write(t, filepath.Join(repo, "a/main.c"), `#include <stdio.h>

int value(void)
{
    return 1;
}

int main(int argc, char **argv)
{
    char text[20] = "";
    FILE *f = fopen(argv[1], "r");
    return !f || !fgets(text, sizeof text, f) || printf("%s %d\n", text, value()) < 0;
}
`)
	write(t, filepath.Join(repo, "b/main.c"), "int main(void) { return 0; }\n")
	const as = "git -c user.name=a -c user.email=a@example.com -c commit.gpgsign=false commit -q --no-verify"
	commit := sh(t, repo, "git init -q; git add .; "+as+" -m one; git rev-parse HEAD")
	sh(t, repo, "echo broken > a/main.c; "+as+" -am two")
	return &Program{
		Name: "demo", source: "file://" + repo, commit: commit,
		data:   serve(t, zipped(t, "demo-1/level", "level1", "demo-1/unused", "x", "../../escaped", "x"), "demo-1/level"),
		target: "demo", path: "demo", args: []string{"DATA/level"},
		Edits: []Edit{{"a/main.c", "int value(", "return 1;", "return 2;", "another number"}},
	}
}

func quiet(string, ...any) {}

func TestGet(t *testing.T) {
	p := program(t)
	outer := t.TempDir()
	sh(t, outer, "git init -q")
	dir := filepath.Join(outer, "it's here")
	r, err := p.Get(context.Background(), dir, quiet)
	if err != nil {
		t.Fatal(err)
	}
	sh(t, outer, r.Build)
	run := func() string {
		out, err := exec.Command(r.Args[0], r.Args[1:]...).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	if got := run(); got != "level1 1" {
		t.Errorf("the program says %q", got)
	}
	db, err := compdb.Load(r.DB, nil)
	if err != nil || len(db) != 2 || db[0].Optimised() != "" || !slices.Contains(db[0].Args, "-g") {
		t.Errorf("compile_commands.json has %v, %v", db, err)
	}
	if changes := sh(t, dir, "git status --porcelain"); changes != "" {
		t.Errorf("not a clean checkout:\n%s", changes)
	}
	if got := sh(t, outer, "find . -name escaped -o -name unused -o -name download -o -name '*.part'"); got != "" {
		t.Errorf("left behind: %s", got)
	}
	if got := sh(t, outer, "git rev-parse -q --verify HEAD || ls .git/hcc-try 2>/dev/null || echo untouched"); got != "untouched" {
		t.Errorf("the repository around it was changed: %s", got)
	}

	if got, want := p.Suggest(dir), "\n"+filepath.Join(dir, "a/main.c")+":5  another number\n  - return 1;\n  + return 2;"; got != want {
		t.Errorf("suggests %q, want %q", got, want)
	}
	source := filepath.Join(dir, "a/main.c")
	time.Sleep(time.Second) // a Mac's make only compares whole seconds
	write(t, source, strings.Replace(read(t, source), "return 1;", "return 2;", 1))
	if got := p.Suggest(dir); got != "" {
		t.Errorf("suggests what was done: %q", got)
	}
	p.source, p.data.url = "file:///nowhere", "https://127.0.0.1:1/"
	if r, err = p.Get(context.Background(), dir, func(f string, _ ...any) { t.Errorf("the second time it says %q", f) }); err != nil {
		t.Fatal(err)
	}
	sh(t, outer, r.Build)
	if got := run(); got != "level1 2" {
		t.Errorf("with the change the program says %q", got)
	}
}

func TestGetAgain(t *testing.T) {
	p := program(t)
	dir := filepath.Join(t.TempDir(), "demo")
	good := p.source
	p.source = "file:///nowhere"
	if _, err := p.Get(context.Background(), dir, quiet); err == nil || !strings.Contains(err.Error(), "git") {
		t.Fatalf("no source, but %v", err)
	}
	commit := p.commit
	p.source, p.commit = good, strings.Repeat("0", 39)+"1"
	if _, err := p.Get(context.Background(), dir, quiet); err == nil {
		t.Fatal("a commit that isn't there was fetched")
	}
	p.commit = commit
	write(t, filepath.Join(dir, "a/main.c"), "half of the file")
	if _, err := p.Get(context.Background(), dir, quiet); err != nil {
		t.Fatal(err)
	}
	if changes := sh(t, dir, "git status --porcelain"); changes != "" {
		t.Errorf("not a clean checkout:\n%s", changes)
	}
}

func TestOthersFolder(t *testing.T) {
	p := program(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a/main.c"), "mine")
	if _, err := p.Get(context.Background(), dir, quiet); err == nil || !strings.Contains(err.Error(), "other files") {
		t.Errorf("%v", err)
	}
	write(t, filepath.Join(dir, ".git", mark), "quake")
	if _, err := p.Get(context.Background(), dir, quiet); err == nil || !strings.Contains(err.Error(), "other files") {
		t.Errorf("another program's folder: %v", err)
	}
	if got := read(t, filepath.Join(dir, "a/main.c")); got != "mine" {
		t.Errorf("it was changed to %q", got)
	}
}

func TestDownload(t *testing.T) {
	good := zipped(t, "x/level", "level1")
	for name, change := range map[string]func(a *archive){
		"other content": func(a *archive) { a.sha256 = strings.Repeat("0", 64) },
		"too long":      func(a *archive) { a.size-- },
		"no such file":  func(a *archive) { a.files = []string{"x/other"} },
	} {
		a, dir := serve(t, good, "x/level"), t.TempDir()
		change(&a)
		if err := a.get(context.Background(), dir, quiet); err == nil {
			t.Errorf("%s: no error", name)
		}
		if left, _ := os.ReadDir(dir); len(left) > 0 {
			t.Errorf("%s: left %v", name, left)
		}
	}
	a, dir := serve(t, good, "x/level"), t.TempDir()
	gone := httptest.NewTLSServer(http.NotFoundHandler())
	defer gone.Close()
	client, a.url = gone.Client(), gone.URL
	if err := a.get(context.Background(), dir, quiet); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("a missing file: %v", err)
	}
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(good) }))
	defer plain.Close()
	moved := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	defer moved.Close()
	client, a.url = moved.Client(), moved.URL
	if err := a.get(context.Background(), dir, quiet); err == nil || !strings.Contains(err.Error(), "without https") {
		t.Errorf("a redirect to http: %v", err)
	}
}

func TestMissing(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("CC", "")
	p := &Program{Name: "demo", needs: []need{
		{"libc", "stdio.h", [4]string{"a", "b", "c", "d"}},
		{"Nonesuch", "nonesuch/a.h", [4]string{"libnone-dev", "none-devel", "none", "none"}},
	}}
	if err := p.check(context.Background()); err == nil || !strings.Contains(err.Error(), "C compiler") {
		t.Errorf("%v", err)
	}
	t.Setenv("CC", cc)
	for _, m := range []struct{ command, want string }{
		{"", "install that first"},
		{"brew", "install that first:\nbrew install git cmake make none"},
		{"pacman", "install that first:\nsudo pacman -S git cmake make none"},
		{"apt-get", "install that first:\nsudo apt-get install git cmake make libnone-dev"},
	} {
		if m.command != "" {
			if err := os.WriteFile(filepath.Join(dir, m.command), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := p.check(context.Background()); err == nil || err.Error() != "demo needs git, cmake, make, Nonesuch; "+m.want {
			t.Errorf("%s: %v", m.command, err)
		}
	}
}

func TestPrograms(t *testing.T) {
	for _, p := range Programs {
		if !strings.HasPrefix(p.source, "https://") || !strings.HasPrefix(p.data.url, "https://") {
			t.Errorf("%s doesn't come through https", p.Name)
		}
		if !regexp.MustCompile("^[0-9a-f]{40}$").MatchString(p.commit) || !regexp.MustCompile("^[0-9a-f]{64}$").MatchString(p.data.sha256) {
			t.Errorf("%s isn't pinned", p.Name)
		}
		for _, n := range p.needs {
			if slices.Contains(n.packages[:], "") {
				t.Errorf("%s: %s lacks a package name", p.Name, n.name)
			}
		}
	}
}
