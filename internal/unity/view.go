package unity

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// View is what the preprocessor makes of a unity file.
type View struct {
	Names  map[string]string // by path: how the compiler writes the names of the sources
	texts  map[string]string // and what is left of them, on the same lines
	spills map[string]bool   // macros with a bracket that they don't close, or a pragma
	counts map[string]bool   // and those that use __COUNTER__
}

var (
	marker = regexp.MustCompile(`^#\s*(?:line\s+)?(\d+)\s+"((?:[^"\\]|\\.)*)"`)
	define = regexp.MustCompile(`^#\s*define\s+(\w+)(?:\([^)]*\))?(.*)`)
)

// Look reads what -E -dD gives. dir is where the compiler ran, and sources are
// those of the unity file.
func Look(preprocessed, dir string, sources []string) *View {
	v := &View{Names: map[string]string{}, texts: map[string]string{}, spills: map[string]bool{}, counts: map[string]bool{}}
	lines, uses := map[string][]string{}, map[string][]string{}
	for _, s := range sources {
		lines[s] = nil
	}
	at, in, n := "", []string(nil), 0
	wanted := false
	leave := func() {
		if wanted {
			lines[at] = in
		}
	}
	for l := range strings.Lines(preprocessed) {
		l = strings.TrimRight(l, "\r\n")
		if strings.HasPrefix(l, "#") {
			if m := marker.FindStringSubmatch(l); m != nil {
				leave()
				n, _ = strconv.Atoi(m[1])
				name, err := strconv.Unquote(`"` + m[2] + `"`)
				if err != nil {
					name = m[2]
				}
				if at = filepath.Clean(name); !filepath.IsAbs(at) {
					at = filepath.Join(dir, at)
				}
				if in, wanted = lines[at]; wanted && v.Names[at] == "" {
					v.Names[at] = name
				}
				continue
			}
			if m := define.FindStringSubmatch(l); m != nil {
				v.macro(m[1], m[2], uses)
				n++
				continue
			}
			if strings.HasPrefix(l, "#undef") {
				n++
				continue
			}
		}
		if wanted {
			for len(in) < n {
				in = append(in, "")
			}
			if n > 0 {
				in[n-1] += l + " "
			}
		}
		n++
	}
	leave()
	for s, l := range lines {
		v.texts[s] = strings.Join(l, "\n") + "\n"
	}
	for more := true; more; {
		more = false
		for n, with := range uses {
			for _, w := range with {
				if v.counts[w] && !v.counts[n] {
					v.counts[n], more = true, true
				}
				if v.spills[w] && !v.spills[n] {
					v.spills[n], more = true, true
				}
			}
		}
	}
	return v
}

func (v *View) macro(name, text string, uses map[string][]string) {
	tokens, ok := cut(text)
	depth := 0
	for i, t := range tokens {
		switch t.text {
		case "_Pragma":
			ok = ok && warns(tokens[i:])
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			if depth--; depth < 0 {
				ok = false
			}
		case "__COUNTER__":
			v.counts[name] = true
		}
		if t.name() {
			uses[name] = append(uses[name], t.text)
		}
	}
	if !ok || depth != 0 {
		v.spills[name] = true
	}
}

var diagnostic = regexp.MustCompile(`^"(GCC|clang)\s+diagnostic\b`)

// warns reports whether a _Pragma is only about warnings.
func warns(tokens []token) bool { return len(tokens) > 2 && diagnostic.MatchString(tokens[2].text) }

// Plain says for each function of a source whether nothing but its own code depends on
// its body. Macros can hide what it is, and a part of it.
func (v *View) Plain(s *Source, path string) []bool {
	out := make([]bool, len(s.Functions))
	is, ok := Scan(v.texts[path])
	if !ok {
		return out
	}
	type place struct{ open, end int }
	there, here := map[place][]Function{}, map[place][]int{}
	for _, f := range is.Functions {
		there[place{f.Open, f.Close}] = append(there[place{f.Open, f.Close}], f)
	}
	for i, f := range s.Functions {
		here[place{f.Open, f.Close}] = append(here[place{f.Open, f.Close}], i)
	}
	for at, all := range here {
		if len(all) != len(there[at]) {
			continue
		}
		for j, i := range all {
			out[i] = s.Functions[i].Plain && there[at][j].Plain && v.whole(s, i)
		}
	}
	return out
}

// whole reports whether the body of a function ends where it seems to, and has no pragma
// that goes on after it.
func (v *View) whole(s *Source, i int) bool {
	f := s.Functions[i]
	for j, t := range s.tokens {
		if t.from >= f.from && t.from < f.to && (v.spills[t.text] || t.text == "_Pragma" && !warns(s.tokens[j:])) {
			return false
		}
	}
	return true
}

// Counts returns a macro in a source that uses __COUNTER__, or "": other texts before it
// change its value.
func (v *View) Counts(s *Source) string {
	for _, t := range s.tokens {
		if t.text == "__COUNTER__" || v.counts[t.text] {
			return t.text
		}
		if t.directive() && strings.Contains(t.text, "__COUNTER__") {
			return "__COUNTER__"
		}
	}
	return ""
}

// Only says what speaks against that the change from one text of a source to another
// is only inside of these functions, or "".
func (v *View) Only(was, is *Source, plain []bool) string {
	if n := v.Counts(is); n != "" {
		return "it uses " + n
	}
	which := func(i int) bool { return plain[i] }
	if len(was.Functions) != len(is.Functions) || was.skeleton(which) != is.skeleton(which) {
		return "other files may depend on what changed"
	}
	for i := range plain {
		if plain[i] && (!is.Functions[i].Plain || !v.whole(is, i)) {
			return is.Functions[i].Head + " has macros or directives that others may depend on"
		}
	}
	return ""
}
