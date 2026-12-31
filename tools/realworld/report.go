package main

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"
)

type result struct {
	program  *program
	outcomes []*outcome
	ready    time.Duration // until hcc had compiled every file, without -now
	failed   string
}

func (r *result) count(f func(*outcome) bool) (n int) {
	for _, o := range r.outcomes {
		if f(o) {
			n++
		}
	}
	return n
}

func (r *result) wrong() int { return r.count(func(o *outcome) bool { return o.is == wrong }) }

func (r *result) functions() int {
	return r.count(func(o *outcome) bool { return o.edit.kind.function() })
}

func (r *result) share() float64 {
	return float64(r.count(func(o *outcome) bool { return o.edit.kind.function() && o.is == live })) / float64(max(1, r.functions()))
}

// times returns the middle and the longest time from a save to its patch.
func (r *result) times() (middle, longest time.Duration) {
	var d []time.Duration
	for _, o := range r.outcomes {
		if o.is == live {
			d = append(d, o.took)
		}
	}
	if len(d) == 0 {
		return 0, 0
	}
	slices.Sort(d)
	return d[len(d)/2], d[len(d)-1]
}

func seconds(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%.2f s", d.Seconds())
	}
	return fmt.Sprintf("%.1f s", d.Seconds())
}

func (r *result) line() string {
	if r.failed != "" {
		first, _, _ := strings.Cut(r.failed, "\n")
		return fmt.Sprintf("| %s | %s | | | | | | |\n", r.program.name, strings.ReplaceAll(first, "|", "/"))
	}
	is := func(v verdict) int { return r.count(func(o *outcome) bool { return o.is == v }) }
	liveFunctions := r.count(func(o *outcome) bool { return o.edit.kind.function() && o.is == live })
	m, l := r.times()
	return fmt.Sprintf("| %s %s | %d | %d | %d (%.0f%%) | %d | %d | %d | %s, at most %s |\n", r.program.title(), r.program.version(),
		len(r.outcomes), r.functions(), liveFunctions, 100*r.share(), is(refused), is(missed), is(wrong), seconds(m), seconds(l))
}

func (p *program) title() string {
	return map[string]string{"doom": "Chocolate Doom", "redis": "Redis", "openttd": "OpenTTD", "imgui": "Dear ImGui", "tmux": "tmux", "sqlite": "SQLite"}[p.name]
}

func (p *program) version() string {
	return strings.TrimLeft(strings.TrimPrefix(p.tag, "chocolate-doom"), "abcdefghijklmnopqrstuvwxyz-")
}

func (t *tool) markdown(done []*result) string {
	var b strings.Builder
	mode := ""
	if t.now {
		mode = ", edits from the start"
	}
	fmt.Fprintf(&b, "### %s/%s, %s%s\n\n", runtime.GOOS, runtime.GOARCH, t.cc, mode)
	b.WriteString("| Program | Edits | Of functions | Live | Refused | No effect | Wrong | Save to live |\n|---|---|---|---|---|---|---|---|\n")
	for _, r := range done {
		b.WriteString(r.line())
	}
	for _, r := range done {
		fmt.Fprintf(&b, "\n**%s**\n\n", r.program.title())
		if r.ready > 0 {
			fmt.Fprintf(&b, "`hcc` had compiled every file after %s.\n\n", seconds(r.ready))
		}
		b.WriteString("| Edit | File | Kind | Result |\n|---|---|---|---|\n")
		for _, o := range r.outcomes {
			is := string(o.is)
			if o.is == live {
				is += ", " + seconds(o.took)
			} else {
				is += ": " + strings.ReplaceAll(o.says, "|", "/")
			}
			fmt.Fprintf(&b, "| %s | `%s` | %s | %s |\n", o.edit.name, o.edit.file, o.edit.kind, is)
		}
	}
	return b.String()
}
