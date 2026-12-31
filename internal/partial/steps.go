package partial

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

type kind uint8

const (
	program kind = iota
	shared
	archive
)

// A step is a command that links a program or library.
type step struct {
	kind    kind
	dir     string
	out     string // absolute, like all paths here
	args    []string
	members []string // of an archive
}

var archiver = regexp.MustCompile(`(^|-)ar(-[\d.]+)?$`)

func steps(dir string, lines []string) map[string]*step {
	out := map[string]*step{}
	for _, l := range lines {
		words, err := compdb.Split(l)
		if err != nil {
			continue // a script of the project's own
		}
		at := dir
		for len(words) > 0 {
			cmd := words
			if i := slices.Index(words, "&&"); i >= 0 {
				cmd, words = words[:i], words[i+1:]
			} else {
				words = nil
			}
			if len(cmd) == 2 && cmd[0] == "cd" {
				at = abs(at, cmd[1])
				continue
			}
			s := parseStep(at, cmd)
			if s == nil {
				continue
			}
			if was := out[s.out]; was != nil && s.kind == archive { // a long list comes in parts
				was.members = append(was.members, s.members...)
				continue
			}
			out[s.out] = s
		}
	}
	return out
}

func parseStep(dir string, cmd []string) *step {
	var args []string
	for _, a := range cmd {
		f, ok := strings.CutPrefix(a, "@")
		if ok {
			if b, err := os.ReadFile(abs(dir, f)); err == nil {
				if more, err := compdb.Split(string(b)); err == nil {
					args = append(args, more...)
					continue
				}
			}
		}
		args = append(args, a)
	}
	if len(args) < 3 {
		return nil
	}
	if archiver.MatchString(filepath.Base(args[0])) {
		s := &step{kind: archive, dir: dir, out: abs(dir, args[2]), args: args[:3]}
		for _, m := range args[3:] {
			s.members = append(s.members, abs(dir, m))
		}
		return s
	}
	s := &step{dir: dir, args: args}
	for i, a := range args {
		switch {
		case a == "-shared" || a == "-dynamiclib" || a == "-bundle":
			s.kind = shared
		case a == "-c" || a == "-r":
			return nil
		case a == "-o" && i+1 < len(args):
			s.out = abs(dir, args[i+1])
		}
	}
	if s.out == "" {
		return nil
	}
	return s
}

func abs(dir, path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	return filepath.Clean(path)
}

type input struct {
	text  string // of an option
	path  string // of a file
	whole bool   // all members of the archive are linked
}

var library = regexp.MustCompile(`\.(so(\.[\d.]+)?|dylib|tbd)$`)

// inputs takes a link command apart. made is for libraries of the project given as -lNAME.
func (s *step) inputs(made map[string]*step) []input {
	var words []string
	for i := 1; i < len(s.args); i++ {
		a := s.args[i]
		if a == "-o" {
			i++
			continue
		}
		if l, ok := strings.CutPrefix(a, "-Wl,"); ok && strings.Contains(l, ".a") {
			parts := strings.Split(l, ",")
			if slices.ContainsFunc(parts, isFile) {
				for _, p := range parts {
					if !isFile(p) {
						p = "-Wl," + p
					}
					words = append(words, p)
				}
				continue
			}
		}
		words = append(words, a)
	}
	var dirs []string
	for i, w := range words {
		if d, ok := strings.CutPrefix(w, "-L"); ok {
			if d == "" && i+1 < len(words) {
				d = words[i+1]
			}
			dirs = append(dirs, abs(s.dir, d))
		}
	}
	var out []input
	whole, saved := false, []bool(nil)
	force := false
	for _, w := range words {
		if l, ok := strings.CutPrefix(w, "-Wl,"); ok || strings.HasPrefix(w, "-") {
			if !ok {
				l = w
			}
			if strings.HasPrefix(l, "--dependency-file") || strings.HasPrefix(l, "-Map") || strings.HasPrefix(l, "--Map") {
				continue // they would write to the project's build folder
			}
			for _, o := range strings.Split(l, ",") {
				switch strings.TrimPrefix(o, "-") {
				case "-whole-archive", "whole-archive", "all_load":
					whole = true
				case "-no-whole-archive", "no-whole-archive":
					whole = false
				case "-push-state", "push-state":
					saved = append(saved, whole)
				case "-pop-state", "pop-state":
					if n := len(saved); n > 0 {
						whole, saved = saved[n-1], saved[:n-1]
					}
				case "force_load":
					force = true
				}
			}
			in := input{text: w}
			if n, ok := strings.CutPrefix(w, "-l"); ok && n != "" {
				if p := find(n, dirs, made); p != "" {
					in = input{path: p, whole: whole}
				}
			}
			out = append(out, in)
			continue
		}
		if isFile(w) {
			out = append(out, input{path: abs(s.dir, w), whole: whole || force})
			force = false
			continue
		}
		out = append(out, input{text: w})
	}
	return out
}

func isFile(a string) bool {
	return !strings.HasPrefix(a, "-") && (strings.HasSuffix(a, ".o") || strings.HasSuffix(a, ".a") || library.MatchString(a))
}

func find(name string, dirs []string, made map[string]*step) string {
	for _, d := range dirs {
		for _, ext := range []string{".so", ".dylib", ".a"} {
			if p := filepath.Join(d, "lib"+name+ext); made[p] != nil {
				return p
			}
		}
	}
	return ""
}
