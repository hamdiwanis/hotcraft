package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const root = "../.."

var developer = []string{"backlog.md", "prototype-plan.md", "real-programs.md", "release.md", "spike-results.md"}

func readPage(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func manual(t *testing.T) map[string]string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(root, "docs", "*.md"))
	pages := map[string]string{"README.md": readPage(t, "README.md")}
	for _, f := range files {
		if name := filepath.Base(f); !slices.Contains(developer, name) {
			pages["docs/"+name] = readPage(t, "docs/"+name)
		}
	}
	return pages
}

var (
	fenced = regexp.MustCompile("(?ms)^```([a-z]*)\n(.*?)^```$")
	span   = regexp.MustCompile("`([^`\n]+(?:\n[^`\n]+)?)`")
)

func spans(text string) (out []string) {
	for _, m := range span.FindAllStringSubmatch(fenced.ReplaceAllString(text, ""), -1) {
		out = append(out, strings.ReplaceAll(m[1], "\n", " "))
	}
	return out
}

func blocks(text, language string) (out []string) {
	for _, m := range fenced.FindAllStringSubmatch(text, -1) {
		if m[1] == language {
			out = append(out, m[2])
		}
	}
	return out
}

// column returns the code in the first cell of the tables with this title. A
// cell with more than code in it is left out.
func column(text, title string) (out []string) {
	in := false
	for l := range strings.Lines(text) {
		cell, _, _ := strings.Cut(strings.TrimPrefix(l, "| "), " |")
		switch {
		case !strings.HasPrefix(l, "|"):
			in = false
		case cell == title:
			in = true
		case in:
			rest := cell
			var found []string
			for _, m := range span.FindAllStringSubmatch(cell, -1) {
				found = append(found, m[1])
				rest = strings.Replace(rest, m[0], "", 1)
			}
			if strings.Trim(strings.ReplaceAll(rest, "<br>", ""), ", ") == "" {
				out = append(out, found...)
			}
		}
	}
	return out
}

func TestDocsLinks(t *testing.T) {
	var files []string
	for _, p := range []string{"*.md", "docs/*.md", "examples/*/*.md", "editors/*/*.md"} {
		found, _ := filepath.Glob(filepath.Join(root, p))
		files = append(files, found...)
	}
	link := regexp.MustCompile(`\]\(([^)\s]+)\)|(?:href|src)="([^"]+)"`)
	linked := map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range link.FindAllStringSubmatch(fenced.ReplaceAllString(string(b), ""), -1) {
			target := m[1] + m[2]
			if strings.Contains(target, "://") {
				continue
			}
			path, anchor, _ := strings.Cut(target, "#")
			to := f
			if path != "" {
				to = filepath.Join(filepath.Dir(f), path)
			}
			if f == filepath.Join(root, "docs", "README.md") {
				linked[to] = true
			}
			text, err := os.ReadFile(to)
			if fi, e := os.Stat(to); e != nil {
				t.Errorf("%s links to %s, which isn't there", f, target)
			} else if anchor != "" && !fi.IsDir() && (err != nil || !anchors(string(text))[anchor]) {
				t.Errorf("%s links to %s, which has no such heading", f, target)
			}
		}
	}
	for _, f := range files {
		if filepath.Dir(f) == filepath.Join(root, "docs") && filepath.Base(f) != "README.md" && !linked[f] {
			t.Errorf("docs/README.md doesn't link to %s", f)
		}
	}
}

// anchors returns what GitHub calls the headings.
func anchors(text string) map[string]bool {
	out := map[string]bool{}
	for l := range strings.Lines(fenced.ReplaceAllString(text, "")) {
		if hashes, title, ok := strings.Cut(l, " "); ok && hashes != "" && strings.Trim(hashes, "#") == "" {
			a := regexp.MustCompile(`[^\p{L}\p{N}_ -]`).ReplaceAllString(strings.ToLower(strings.TrimSpace(title)), "")
			a = strings.ReplaceAll(a, " ", "-")
			for i, base := 1, a; out[a]; i++ {
				a = fmt.Sprintf("%s-%d", base, i)
			}
			out[a] = true
		}
	}
	return out
}

func commands() map[string][]string {
	out := map[string][]string{}
	name := ""
	for l := range strings.Lines(usage) {
		if m := regexp.MustCompile(`^  hcc ([a-z]+)`).FindStringSubmatch(l); m != nil {
			name = m[1]
			out[name] = nil
		} else if !strings.HasPrefix(l, "      ") {
			name = ""
		}
		if name != "" {
			for _, m := range regexp.MustCompile(`\[(-[a-z][a-z-]*)`).FindAllStringSubmatch(l, -1) {
				out[name] = append(out[name], m[1])
			}
		}
	}
	out["doctor"], out["report"] = out["run"], out["run"]
	return out
}

func TestDocsCommands(t *testing.T) {
	known := commands()
	page := readPage(t, "docs/commands.md")
	var documented []string
	for _, c := range column(page, "Command") {
		documented = append(documented, strings.TrimPrefix(c, "hcc "))
	}
	same(t, "commands in hcc's usage and in docs/commands.md", slices.Collect(maps.Keys(known)), documented)

	var defined, used, options []string
	for _, f := range parse(t, "cmd/hcc") {
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok && len(c.Args) >= 3 {
				if s, ok := c.Fun.(*ast.SelectorExpr); ok && regexp.MustCompile("^(String|Bool|Int|Float64|Duration|Func)(Var)?$").MatchString(s.Sel.Name) {
					defined = append(defined, "-"+wording(c.Args[len(c.Args)-3]))
				}
			}
			return true
		})
	}
	for _, o := range known {
		used = append(used, o...)
	}
	for _, o := range column(page, "Option") {
		o, _, _ = strings.Cut(o, " ")
		options = append(options, o)
	}
	same(t, "options in the code and in hcc's usage", defined, used)
	same(t, "options in the code and in docs/commands.md", defined, options)

	line := regexp.MustCompile(`(?:^|[ \n])hcc ([a-z]+)\b(?:$|[ \n])((?:-[a-z-]+ (?:"[^"]*"|[^-\s]\S*)? ?)*)`)
	for name, p := range manual(t) {
		messages := slices.Concat(column(p, "Message"), column(p, "What you see"))
		written := slices.DeleteFunc(spans(p), func(s string) bool { return !strings.HasPrefix(s, "hcc ") || slices.Contains(messages, s) })
		for _, s := range append(written, blocks(p, "bash")...) {
			for _, m := range line.FindAllStringSubmatch(s, -1) {
				if _, ok := known[m[1]]; !ok {
					t.Errorf("%s: there is no hcc %s", name, m[1])
				}
				for _, o := range regexp.MustCompile(`(?:^| )(-[a-z][a-z-]*)`).FindAllStringSubmatch(regexp.MustCompile(`"[^"]*"`).ReplaceAllString(m[2], ""), -1) {
					if !slices.Contains(known[m[1]], o[1]) {
						t.Errorf("%s: hcc %s has no %s", name, m[1], o[1])
					}
				}
			}
		}
	}
}

func TestDocsSettings(t *testing.T) {
	var known []string
	for _, f := range parse(t, "internal/config") {
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CompositeLit); ok && len(c.Elts) == 3 && c.Type == nil {
				known = append(known, wording(c.Elts[0]))
			}
			return true
		})
	}
	same(t, "settings in the code and in docs/settings.md", known, column(readPage(t, "docs/settings.md"), "Setting"))
	pages := manual(t)
	delete(pages, "docs/protocol.md")
	for name, p := range pages {
		for _, b := range blocks(p, "json") {
			if strings.Contains(b, "cppdbg") { // for VS Code
				continue
			}
			for _, m := range regexp.MustCompile(`"([a-z_]+)":`).FindAllStringSubmatch(b, -1) {
				if !slices.Contains(known, m[1]) {
					t.Errorf("%s: there is no setting %q", name, m[1])
				}
			}
		}
	}
}

func TestDocsVariables(t *testing.T) {
	internal := []string{
		"HOTCRAFT_SOCKET", "HOTCRAFT_RECORD", "HOTCRAFT_RECORD_WITH", "HOTCRAFT_ATTACH_LIB", "HOTCRAFT_ATTACH_SOCKET", "HOTCRAFT_ATTACH_SCRIPT",
		"PATH", "PWD", "HOMEBREW_PREFIX", "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE",
		"LANG", "LC_ALL", "LC_CTYPE", "PRETTY_NAME", "SUDO_USER", "SUDO_UID",
		"L_Z",                             // in names
		"ASAN_OPTIONS",                    // the doctor explains it
		"HOTCRAFT_POOL", "HOTCRAFT_SETUP", // for tests
	}
	name := regexp.MustCompile(`^(CC|CXX|PATH|PWD|LANG|LC_ALL|TMPDIR|VISUAL|EDITOR|[A-Z]+_[A-Z_]*[A-Z])=?$`)
	var known, documented []string
	for _, dir := range packages(t) {
		for _, f := range parse(t, dir) {
			ast.Inspect(f, func(n ast.Node) bool {
				if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
					if m := name.FindStringSubmatch(wording(l)); m != nil && !slices.Contains(internal, m[1]) {
						known = append(known, m[1])
					}
				}
				return true
			})
		}
	}
	for _, p := range manual(t) {
		for _, v := range column(p, "Variable") {
			v, _, _ = strings.Cut(v, "=")
			documented = append(documented, v)
		}
	}
	same(t, "environment variables in the code and in the manual", known, documented)
}

func same(t *testing.T, what string, a, b []string) {
	t.Helper()
	for _, v := range [][2][]string{{a, b}, {b, a}} {
		for _, s := range v[0] {
			if !slices.Contains(v[1], s) {
				t.Errorf("%s differ: %s", what, s)
			}
		}
	}
	if len(a) == 0 {
		t.Errorf("no %s", what)
	}
}

func packages(t *testing.T) []string {
	out := []string{"cmd/hcc"}
	dirs, _ := filepath.Glob(filepath.Join(root, "internal", "*"))
	for _, d := range dirs {
		out = append(out, "internal/"+filepath.Base(d))
	}
	return out
}

// parse reads a package's files for every system.
func parse(t *testing.T, dir string) map[string]*ast.File {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(root, dir, "*.go"))
	out := map[string]*ast.File{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		a, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(f)] = a
	}
	return out
}

const unknown = "\x00"

// wording returns what an expression makes, with unknown for the parts that are only
// known at run time.
func wording(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			s, _ := strconv.Unquote(e.Value)
			return strings.ReplaceAll(regexp.MustCompile(`%(\[\d+\])?[-+# 0]*[0-9.]*[a-zA-Z]`).ReplaceAllString(s, unknown), "_Z"+unknown, unknown)
		}
	case *ast.ParenExpr:
		return wording(e.X)
	case *ast.BinaryExpr:
		return wording(e.X) + wording(e.Y)
	case *ast.CallExpr:
		if s, ok := e.Fun.(*ast.SelectorExpr); ok && len(e.Args) > 0 {
			switch s.Sel.Name {
			case "Errorf", "Sprintf", "reason", "New":
				return wording(e.Args[0])
			}
		}
	}
	return unknown
}

func patterns(message string) (out []*regexp.Regexp) {
	for l := range strings.SplitSeq(message, "\n") {
		if letters := regexp.MustCompile(`[a-zA-Z]`).FindAllString(l, -1); len(letters) >= 10 && strings.Contains(strings.TrimSpace(l), " ") {
			out = append(out, regexp.MustCompile("^"+strings.ReplaceAll(regexp.QuoteMeta(l), unknown, "(?s:.+)")+"$"))
		}
	}
	return out
}

func refusals(t *testing.T) (out []*regexp.Regexp) {
	t.Helper()
	add := func(e ast.Expr) { out = append(out, patterns(wording(e))...) }
	each := func(es []ast.Expr) {
		for _, e := range es {
			add(e)
		}
	}
	for _, dir := range []string{"internal/link", "internal/session", "internal/move"} {
		files := parse(t, dir)
		for _, other := range []string{
			"fast.go",                   // only leads to a slower compile
			"crash.go", "exceptions.go", // docs/restart.md has these
			"x86.go", // code.go says it in its own words
		} {
			delete(files, other)
		}
		for _, f := range files {
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.FuncDecl:
					return n.Name.Name != "Error"
				case *ast.CallExpr:
					name := ""
					switch f := n.Fun.(type) {
					case *ast.Ident:
						name = f.Name
					case *ast.SelectorExpr:
						name = f.Sel.Name
					}
					if name == "append" {
						if to, ok := n.Args[0].(*ast.Ident); ok && to.Name == "reasons" {
							each(n.Args[1:])
						}
					} else if name == "reason" || dir != "internal/session" && (name == "Errorf" || name == "New") {
						add(n)
					}
				case *ast.KeyValueExpr:
					if k, ok := n.Key.(*ast.Ident); ok && k.Name == "Reasons" {
						if l, ok := n.Value.(*ast.CompositeLit); ok {
							each(l.Elts)
						}
					}
				case *ast.AssignStmt:
					for i, to := range n.Lhs {
						name := ""
						switch to := to.(type) {
						case *ast.Ident:
							name = to.Name
						case *ast.SelectorExpr:
							name = to.Sel.Name
						case *ast.IndexExpr:
							if x, ok := to.X.(*ast.Ident); ok {
								name = x.Name
							}
						}
						if slices.Contains([]string{"r", "why", "unsure", "names"}, name) && len(n.Rhs) == len(n.Lhs) {
							add(n.Rhs[i])
						}
					}
				case *ast.ReturnStmt:
					for _, r := range n.Results {
						switch r := r.(type) {
						case *ast.CallExpr:
						case *ast.CompositeLit:
							each(r.Elts)
						default:
							add(r)
						}
					}
				}
				return true
			})
		}
	}
	return out
}

func errorsIn(t *testing.T, dir string, names ...string) (out []*regexp.Regexp) {
	t.Helper()
	files := parse(t, dir)
	for _, f := range names {
		ast.Inspect(files[f], func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if s, ok := c.Fun.(*ast.SelectorExpr); ok && slices.Contains([]string{"Errorf", "New", "Sprintf"}, s.Sel.Name) {
					out = append(out, patterns(wording(c))...)
				}
			}
			return true
		})
	}
	return out
}

func TestDocsMessages(t *testing.T) {
	var printed []*regexp.Regexp
	var all strings.Builder
	for _, dir := range packages(t) {
		for _, f := range parse(t, dir) {
			ast.Inspect(f, func(n ast.Node) bool {
				if e, ok := n.(ast.Expr); ok {
					if s := wording(e); s != unknown {
						printed = append(printed, patterns(s)...)
						all.WriteString(s + "\n")
					}
				}
				return true
			})
		}
	}
	agentC := readPage(t, "internal/agent/lib/agent.c")
	said := func(text string) (out []*regexp.Regexp) {
		for _, m := range regexp.MustCompile(`FAIL\("([^"]+)"[,)]`).FindAllStringSubmatch(text, -1) {
			out = append(out, patterns("agent: "+regexp.MustCompile(`%#?[a-z]+`).ReplaceAllString(m[1], unknown))...)
		}
		return out
	}
	printed = append(printed, said(agentC)...)
	for name, p := range manual(t) {
		for _, m := range slices.Concat(column(p, "Message"), column(p, "What you see")) {
			if !strings.Contains(all.String(), m) && !slices.ContainsFunc(printed, func(r *regexp.Regexp) bool { return r.MatchString(m) }) {
				t.Errorf("%s: hcc never says %q", name, m)
			}
		}
	}

	covered := func(name string, reasons []*regexp.Regexp) {
		t.Helper()
		if len(reasons) == 0 {
			t.Error("found no messages for " + name)
		}
		in := spans(readPage(t, name))
		for _, r := range reasons {
			r := regexp.MustCompile("(^|: |, and |, but )" + strings.TrimPrefix(r.String(), "^")) // it can be the end of another
			if !slices.ContainsFunc(in, r.MatchString) {
				t.Errorf("%s doesn't explain %s", name, strings.ReplaceAll(r.String(), "(?s:.+)", "…"))
			}
		}
	}
	covered("docs/refusals.md", refusals(t))
	_, say, _ := strings.Cut(agentC, "static int say(")
	say, _, _ = strings.Cut(say, "\n}")
	covered("docs/refusals.md", said(say))
	covered("docs/restart.md", errorsIn(t, "internal/session", "crash.go", "exceptions.go"))
	covered("docs/troubleshooting.md", errorsIn(t, "internal/attach", "attach.go", "attach_other.go", "target_linux_amd64.go", "load_linux_amd64.go", "process_linux_amd64.go"))
}
