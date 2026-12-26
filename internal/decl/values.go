package decl

import (
	"slices"
	"strconv"
	"strings"
)

// made is what the functions of a file can be made from.
type made struct {
	bodies map[string]string   // the names in each function, with a # those that #if looks at
	values map[string][]string // macros, constants and enumerators
}

func (p *File) from() *made {
	p.once.Do(func() {
		p.made = &made{map[string]string{}, map[string][]string{}}
		(&File{funcs: map[string][]string{}, words: map[string][]string{}, text: p.text}).scan(p.made)
	})
	return p.made
}

func (m *made) value(name string, is []string) {
	if m != nil {
		name = strings.Clone(name)
		m.values[name] = append(m.values[name], strings.Clone(strings.Join(is, " ")))
	}
}

func (s *scanner) function(now []string, from int) {
	if s.made == nil {
		return
	}
	for _, n := range names(now) {
		s.bodies[strings.Clone(n)] += s.names(from) + " "
		if slices.Contains(now, "constexpr") || slices.Contains(now, "consteval") {
			s.value(n, s.said(from))
		}
	}
}

// said returns the text from a token to the current one.
func (s *scanner) said(from int) []string { return s.whole[from:min(s.at+1, len(s.whole))] }

// names returns the names in it.
func (s *scanner) names(from int) string {
	seen := map[string]bool{}
	var out []string
	add := func(mark string, list []string) {
		for _, t := range list {
			if isName(t) && !seen[mark+t] {
				seen[mark+t] = true
				out = append(out, mark+t)
			}
		}
	}
	add("", s.tokens[from:min(s.at+1, len(s.tokens))])
	i, _ := slices.BinarySearchFunc(s.ifs, from+1, func(t test, at int) int { return t.at - at })
	for ; i < len(s.ifs) && s.ifs[i].at <= s.at; i++ {
		add("#", s.ifs[i].line[1:])
	}
	return strings.Join(out, " ")
}

// variables notes the constants of a declaration, and the code in the initial
// value of a variable.
func (s *scanner) variables(now []string, from int) {
	if s.made == nil {
		return
	}
	first := func(t string) int {
		if i := slices.Index(now, t); i >= 0 {
			return i
		}
		return len(now)
	}
	is := min(first("const"), first("constexpr"), first("constinit"))
	constant := is < min(first("<"), first("="), first("("))
	depth, last := 0, -1 // the last name
	braces := slices.Contains(s.tokens[from:s.at], "{")
	set := func(certain bool) {
		if last < 0 {
			return
		}
		if certain && constant && (last == 0 || now[last-1] != "*") {
			s.value(now[last], s.said(from))
		}
		if braces {
			s.bodies[strings.Clone(now[last])] += s.names(from) + " "
		}
	}
	assigned := false
	for i, t := range now {
		switch {
		case t == "(" || t == "[":
			depth++
		case t == ")" || t == "]":
			depth--
		case depth > 0:
		case t == "=":
			set(true)
			last, assigned = -1, true
		case t == ",":
			set(braces)
			last, assigned = -1, false
		case isName(t) && !assigned:
			last = i
		}
	}
	if !function(now) {
		set(braces)
	}
}

// enumerators reads what is between two tokens.
func (s *scanner) enumerators(from, to int) {
	if s.made == nil {
		return
	}
	first, n, name, depth := "", 0, "", 0
	for i := from; i <= min(to, len(s.tokens)-1); i++ {
		switch t := s.tokens[i]; {
		case i == to || t == "," && depth == 0:
			if name != "" {
				s.value(name, []string{first, "+", strconv.Itoa(n)})
			}
			name, n = "", n+1
		case t == "=" && depth == 0 && name != "":
			j := i + 1
			for ; j < to && (s.tokens[j] != "," || depth > 0); j++ {
				depth += level[s.tokens[j]]
			}
			first, n, i = strings.Join(s.whole[i+1:j], " "), 0, j-1
		case depth == 0 && name == "" && isName(t):
			name = t
		default:
			depth += level[t]
		}
	}
}

var level = map[string]int{"(": 1, "[": 1, "{": 1, ")": -1, "]": -1, "}": -1}

// From returns the macros and constants that a function is made from, and what
// they are. Those that only #if looks at have a # before the name. The function
// can have copies of others in it (inlined). If its text isn't found, it may be
// made from any.
func (v *View) From(name string, inlined bool) map[string]string {
	out := map[string]string{}
	seen := map[string]bool{}
	var follow func(names []string)
	follow = func(names []string) {
		for _, n := range names {
			if seen[n] {
				continue
			}
			seen[n] = true
			bare := strings.TrimPrefix(n, "#")
			is, tests := v.is(bare)
			if len(is) > 0 || bare != n {
				out[n] = strings.Join(is, "\n")
			}
			for _, t := range is {
				follow(strings.Fields(t))
			}
			if len(is) > 1 {
				follow(tests)
			}
			if inlined && bare == n {
				follow(v.body(n))
			}
		}
	}
	if body := v.body(name); body != nil {
		follow(body)
		return out
	}
	for _, f := range v.files {
		for n := range f.from().values {
			follow([]string{n})
		}
	}
	return out
}

func (v *View) body(name string) (out []string) {
	for _, f := range v.files {
		out = append(out, strings.Fields(f.from().bodies[name])...)
	}
	return out
}

// Has reports whether one of the files has a function's code.
func (v *View) Has(function string) bool { return v.body(function) != nil }

// is returns what a macro or constant is, and what #if looks at near it.
func (v *View) is(name string) (out, tests []string) {
	for _, f := range v.files {
		if list := f.from().values[name]; len(list) > 0 {
			out = append(out, list...)
			for _, t := range f.tests {
				for _, w := range strings.Fields(t)[1:] {
					if isName(w) {
						tests = append(tests, "#"+w)
					}
				}
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out), tests
}

// Differ returns those of the macros and constants that are something else in
// these files. One that is gone doesn't count, as nothing says what it would be
// now.
func (v *View) Differ(from map[string]string) map[string]string {
	out := map[string]string{}
	for n, was := range from {
		bare := strings.TrimPrefix(n, "#")
		is, _ := v.is(bare)
		if now := strings.Join(is, "\n"); now != was && (now != "" || bare != n) {
			out[bare] = now
		}
	}
	return out
}
