package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/private"
)

const reportName = "hcc-report.txt"

// told are the only environment variables that get into a report.
var told = []string{"CC", "CXX", "ASAN_OPTIONS", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "HOTCRAFT_CACHE", "HOTCRAFT_FAST", "HOTCRAFT_PAUSE", "HOTCRAFT_RESTART", "LANG", "LC_ALL", "TMPDIR", "XDG_CACHE_HOME"}

// kept gets hcc's messages too, for a report.
var kept io.Writer

// Without these messages, only a report lacks something.
func (r *runner) keep() {
	path, err := r.messagesPath()
	if err != nil || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	os.Remove(path) // an earlier run may go on, and write into its own file
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintf(f, "%s hcc %s\n", time.Now().Format(time.DateTime), versionText())
		kept = f
	}
}

func (r *runner) messagesPath() (string, error) {
	cache, err := private.Cache()
	if err != nil {
		return "", err
	}
	program := r.args[0]
	if strings.Contains(program, "/") {
		if program, err = filepath.Abs(program); err != nil {
			return "", err
		}
	}
	sum := sha256.Sum256([]byte(program))
	return filepath.Join(cache, "messages", hex.EncodeToString(sum[:8])), nil
}

func (r *runner) writeReport() error {
	var b strings.Builder
	section := func(title, text string) {
		if text = strings.TrimSpace(text); text == "" {
			text = "(none)"
		}
		fmt.Fprintf(&b, "\n== %s ==\n\n%s\n", title, text)
	}
	fmt.Fprintf(&b, "hcc report, %s\n", time.Now().Format(time.DateTime))
	section("versions", versions())
	var env string
	for _, name := range told {
		if v, ok := os.LookupEnv(name); ok {
			env += name + "=" + v + "\n"
		}
	}
	section("environment (only "+strings.Join(told, ", ")+")", env)

	started := "program: " + compdb.Quote(r.args...) + "\nbuild: " + r.command + "\ncompile commands: " + r.db
	if r.exe != "" {
		started += "\n-exe " + compdb.Quote(r.exe)
	}
	for _, args := range r.and {
		started += "\n-and " + compdb.Quote(compdb.Quote(args...))
	}
	if len(r.args) == 0 {
		started = ""
	}
	section("started with", started)
	set := ""
	if r.settings.Path != "" {
		text, _ := os.ReadFile(r.settings.Path)
		set = r.settings.Path + "\n" + string(text)
	}
	section("settings", set)

	last := ""
	if len(r.args) > 0 {
		if path, err := r.messagesPath(); err == nil {
			text, _ := os.ReadFile(path)
			last = tail(string(text), 1000)
		}
	}
	var found bytes.Buffer
	var commands []compdb.Entry
	messages = &found
	for _, r := range r.all() {
		(&doctor{runner: r}).examine()
		if r.s != nil {
			commands = append(commands, r.s.Commands()...)
		} else if r.db != "" && r.rec == nil {
			more, _ := compdb.Load(r.db, nil)
			commands = append(commands, more...)
		}
	}
	messages = os.Stderr
	section("hcc doctor", found.String())
	section("compile commands", kinds(commands))
	section("messages of the last run", last)

	text := b.String()
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		text = strings.ReplaceAll(text, home, "~")
	}
	if err := os.WriteFile(reportName, []byte(text), 0o600); err != nil {
		return err
	}
	path, _ := filepath.Abs(reportName)
	say("✓", "wrote %s", path)
	say("·", "in it: versions, what hcc doctor found, the command lines of the program, its build and its compiles, hotcraft.json, and hcc's messages from the last run, which can quote your code. No environment variables but those it lists")
	say("·", "nothing was sent. Read it before you give it to somebody")
	if len(r.args) == 0 {
		say("·", "without a program it says little. Give hcc report what you give hcc run")
	}
	return nil
}

func versions() string {
	lines := []string{
		"hcc " + versionText() + " (" + runtime.Version() + ", " + runtime.GOOS + "/" + runtime.GOARCH + fmt.Sprintf(", %d processors)", runtime.NumCPU()),
		says("uname", "-srm"),
		"cc: " + says(cmp.Or(os.Getenv("CC"), "cc"), "--version"),
		"c++: " + says(cmp.Or(os.Getenv("CXX"), "c++"), "--version"),
	}
	if runtime.GOOS == "darwin" {
		return strings.Join(append(lines, "macOS "+says("sw_vers", "-productVersion")), "\n")
	}
	release, _ := os.ReadFile("/etc/os-release")
	for l := range strings.Lines(string(release)) {
		if name, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
			lines = append(lines, strings.Trim(name, "\"\n"))
		}
	}
	return strings.Join(append(lines, "C library: "+says("ldd", "--version")), "\n")
}

func kinds(entries []compdb.Entry) string {
	files := map[string][]string{}
	var order []string
	for _, e := range entries {
		way := e.Options()
		if files[way] == nil {
			order = append(order, way)
		}
		files[way] = append(files[way], e.Source)
	}
	slices.SortStableFunc(order, func(a, b string) int { return len(files[b]) - len(files[a]) })
	var out strings.Builder
	for _, way := range order {
		more := ""
		if n := len(files[way]); n > 1 {
			more = fmt.Sprintf(" and %d more", n-1)
		}
		fmt.Fprintf(&out, "%s%s:\n%s\n", files[way][0], more, way)
	}
	return out.String()
}
