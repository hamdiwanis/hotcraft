// Package decl reads what C and C++ files declare about functions. A compiler
// relies on a declaration where it compiles a call: that the function never
// returns or throws, or that it only computes a result.
package decl

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// File is one source or header.
type File struct {
	funcs map[string][]string // the declarations, by the function's name
	words map[string][]string // macros and names of types
	tests []string            // what #if and its like look at

	stands map[string][]string // aliases of types
}

// View is all that a compiler read for one source.
type View struct {
	files []*File

	once  sync.Once
	fixed map[string]bool
}

func Read(text []byte) *File {
	p := &File{funcs: map[string][]string{}, words: map[string][]string{}}
	s := scanner{tokens: p.tokens(string(text)), File: p}
	p.aliases(s.tokens)
	for s.at < len(s.tokens) {
		s.scope()
		s.at++
	}
	if s.open { // #if and #else have braces that don't match
		text := strings.Join(s.tokens, " ")
		for i, t := range s.tokens[1:] {
			if n := s.tokens[i]; t == "(" && isName(n) {
				p.funcs[strings.Clone(n)] = []string{text}
			}
		}
	}
	return p
}

func NewView(files []*File) *View { return &View{files: files} }

// next returns the first token of a text, without what is in a string. Blanks and
// comments give a blank.
func next(text string) (token string, size int) {
	after := func(from int, end string) int {
		if i := strings.Index(text[from:], end); i >= 0 {
			return from + i + len(end)
		}
		return len(text)
	}
	word := func(from int) int {
		for from < len(text) && letter(text[from]) {
			from++
		}
		return from
	}
	switch c := text[0]; {
	case c == '\n':
		return "\n", 1
	case c <= ' ':
		return " ", 1
	case strings.HasPrefix(text, "//"):
		return " ", max(after(0, "\n")-1, 1)
	case strings.HasPrefix(text, "/*"):
		return " ", after(2, "*/")
	case strings.HasPrefix(text, "::"):
		return "::", 2
	case c == '"' || c == '\'':
		for i := 1; i < len(text) && text[i] != '\n'; i++ {
			if text[i] == '\\' {
				i++
			} else if text[i] == c {
				return `""`, i + 1
			}
		}
		return " ", 1
	case c >= '0' && c <= '9':
		n := word(1)
		for n+1 < len(text) && (text[n] == '.' || text[n] == '\'' && letter(text[n+1])) {
			n = word(n + 1)
		}
		return text[:n], n
	case letter(c):
		n := word(1)
		if t := text[:n]; n < len(text) && text[n] == '"' && strings.HasSuffix(t, "R") && n <= 3 {
			if open := strings.Index(text[n:], "("); open > 0 && open <= 17 {
				return `""`, after(n+open, ")"+text[n+1:n+open]+`"`)
			}
		}
		return text[:n], n
	}
	return text[:1], 1
}

func letter(c byte) bool {
	return c == '_' || c == '$' || c|0x20 >= 'a' && c|0x20 <= 'z' || c >= '0' && c <= '9' || c >= 0x80
}

// tokens cuts a text up. It keeps the preprocessor's lines to itself.
func (p *File) tokens(text string) (out []string) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\\\r\n", " "), "\\\n", " ")
	fresh := true // nothing else is on this line yet
	var line []string
	inside := false
	for text != "" {
		t, n := next(text)
		text = text[n:]
		switch {
		case t == "\n":
			if inside {
				p.directive(line)
			}
			fresh, inside, line = true, false, nil
		case t == " ":
		case t == "#" && fresh:
			inside = true
		case inside:
			line = append(line, t)
		default:
			out, fresh = append(out, t), false
		}
	}
	if inside {
		p.directive(line)
	}
	return out
}

func (p *File) directive(line []string) {
	if len(line) < 2 {
		return
	}
	switch line[0] {
	case "define", "undef":
		n := strings.Clone(line[1])
		p.words[n] = append(p.words[n], strings.Join(line, " "))
	case "if", "ifdef", "ifndef", "elif", "elifdef", "elifndef":
		p.tests = append(p.tests, strings.Join(line, " "))
	}
}

type scanner struct {
	*File
	tokens []string
	at     int
	open   bool // braces that nothing closes
}

// skip goes to the end of a group in brackets.
func (s *scanner) skip() {
	for depth := 0; s.at < len(s.tokens); s.at++ {
		switch s.tokens[s.at] {
		case "{", "(", "[":
			depth++
		case "}", ")", "]":
			if depth--; depth <= 0 {
				return
			}
		}
	}
	s.open = true
}

func (s *scanner) inner() {
	s.at++
	s.scope()
	s.open = s.open || s.at >= len(s.tokens)
}

// scope reads declarations up to the end of the braces that they are in.
func (s *scanner) scope() {
	var now []string
	for ; s.at < len(s.tokens); s.at++ {
		switch t := s.tokens[s.at]; t {
		case "}":
			s.add(now)
			return
		case ";":
			s.add(now)
			now = nil
		case ":":
			if n := len(now); n > 0 && slices.Contains([]string{"public", "private", "protected"}, now[0]) {
				now = nil
				continue
			}
			now = append(now, t)
		case "(", "[":
			from := s.at
			s.skip()
			now = append(now, s.tokens[from:min(s.at+1, len(s.tokens))]...)
		case "{":
			has := func(list ...string) bool {
				return slices.ContainsFunc(list, func(w string) bool { return slices.Contains(now, w) })
			}
			switch n := len(now); {
			case has("namespace"), n > 1 && now[n-2] == "extern" && now[n-1] == `""`:
				s.inner()
				now = nil
			case has("class", "struct", "union") && (!function(now) || isName(now[n-1]) && !ends[now[n-1]]):
				s.inner()
			case has("enum") || !function(now) || n > 0 && now[n-1] == "=":
				s.skip()
			default:
				s.skip()
				s.add(now)
				now = nil
			}
		default:
			now = append(now, t)
		}
	}
	s.add(now)
}

// ends are the words that come after a function's parameters.
var ends = map[string]bool{"const": true, "volatile": true, "noexcept": true, "override": true, "final": true, "try": true}

func function(now []string) bool { return len(names(now)) > 0 }

var not = map[string]bool{"__attribute__": true, "__attribute": true, "__declspec": true, "alignas": true, "_Alignas": true, "noexcept": true, "throw": true,
	"decltype": true, "typeof": true, "__typeof__": true, "requires": true, "explicit": true, "asm": true, "__asm__": true, "__asm": true, "static_assert": true, "_Static_assert": true}

// names returns what may be the function's name: macros look like one too.
func names(now []string) (out []string) {
	depth := 0
	for i, t := range now {
		switch t {
		case "(", "[":
			if n := i - 1; t == "(" && depth == 0 && n >= 0 && !not[now[n]] {
				if isName(now[n]) && now[n] != "operator" {
					out = append(out, now[n])
				} else if slices.Contains(now[max(0, i-4):i], "operator") {
					out = append(out, "operator")
				}
			}
			depth++
		case ")", "]":
			depth--
		}
	}
	return out
}

func isName(t string) bool {
	return letter(t[0]) && (t[0] < '0' || t[0] > '9')
}

func (s *scanner) add(now []string) {
	if len(now) == 0 {
		return
	}
	text := strings.Join(now, " ")
	switch now[0] {
	case "typedef":
		depth, last := 0, ""
		for i, t := range now {
			switch {
			case t == "(" || t == "[":
				depth++
			case t == ")" || t == "]":
				depth--
			case isName(t) && (depth == 0 || depth == 1 && now[i-1] == "*"):
				last = t
			}
		}
		last = strings.Clone(last)
		s.words[last] = append(s.words[last], text)
		return
	case "using":
		if len(now) > 1 {
			n := strings.Clone(now[1])
			s.words[n] = append(s.words[n], text)
		}
		return
	}
	for _, n := range names(now) {
		n = strings.Clone(n)
		s.funcs[n] = append(s.funcs[n], text)
	}
}

// Changed returns the names of functions that may be declared in another way.
func Changed(old, new *View) map[string]bool {
	return changed(old, new, func(text string) string { return text }, func(string) bool { return true })
}

// Broken returns those of which something else is promised now than before: that
// they never return, or never throw. Even without optimisation, a compiler
// leaves out what would come after. It also returns those that are called in
// another way.
func Broken(old, new *View) map[string]bool {
	if old == nil || new == nil {
		return nil
	}
	out := says(old, new, promise)
	maps.Copy(out, says(old, new, convention))
	maps.Copy(out, says(new, old, convention)) // to have none is one too
	return out
}

// recall keeps the last result: if a file's braces don't match, all its names
// have the same long text.
func recall[T any](f func(text string) T) func(string) T {
	var last string
	is := f("")
	return func(text string) T {
		if text != last {
			last, is = text, f(text)
		}
		return is
	}
}

// says compares only what matches in each declaration.
func says(old, new *View, what *regexp.Regexp) map[string]bool {
	words := reaches(slices.Concat(old.files, new.files), nil, what.MatchString)
	return changed(old, new, recall(func(text string) string {
		return strings.Join(what.FindAllString(text, -1), " ") + " " +
			strings.Join(slices.DeleteFunc(strings.Fields(text), func(t string) bool { return !words[t] }), " ")
	}), func(n string) bool { return words[n] })
}

var promise = regexp.MustCompile(`\b(_*[nN]oreturn_*|_*nothrow_*|_*returns_twice_*|(noexcept|throw)( \([^()]*(\([^()]*\)[^()]*)*\))?)( |$)`)

var convention = regexp.MustCompile(`\b_*(ms_abi|sysv_abi|regcall|vectorcall|preserve_(most|all|none)|swift(async)?call|aarch64_vector_pcs|no_calle[er]_saved_registers)_*( |$)`)

// changed compares what is left of each declaration, and looks only at some
// macros and types.
func changed(old, new *View, of func(text string) string, matters func(word string) bool) map[string]bool {
	out := map[string]bool{}
	if old == nil || new == nil {
		return out
	}
	only := func(v, than *View) (out []*File) {
		for _, f := range v.files {
			if !slices.Contains(than.files, f) {
				out = append(out, f)
			}
		}
		return out
	}
	was, is := only(old, new), only(new, old)
	if len(was)+len(is) == 0 {
		return out
	}
	all := func(side []*File, in func(*File) map[string][]string, of func(string) string) map[string][]string {
		out := map[string][]string{}
		for _, f := range side {
			for n, list := range in(f) {
				for _, t := range list {
					out[n] = append(out[n], of(t))
				}
			}
		}
		return out
	}
	lost := func(a, b map[string][]string, out map[string]bool) {
		for n, list := range a {
			if slices.ContainsFunc(list, func(t string) bool { return strings.TrimSpace(t) != "" && !slices.Contains(b[n], t) }) {
				out[n] = true
			}
		}
	}
	funcs, words := func(f *File) map[string][]string { return f.funcs }, func(f *File) map[string][]string { return f.words }
	lost(all(was, funcs, of), all(is, funcs, of), out)
	first, same := map[string]bool{}, func(t string) string { return t }
	lost(all(was, words, same), all(is, words, same), first)
	lost(all(is, words, same), all(was, words, same), first)
	files := slices.Concat(old.files, new.files)
	moving := reaches(files, first, func(string) bool { return false })
	maps.DeleteFunc(moving, func(n string, _ bool) bool { return !matters(n) })
	uses := recall(func(text string) bool {
		return slices.ContainsFunc(strings.Fields(text), func(t string) bool { return moving[t] })
	})
	tests := func(side []*File) (out []string) {
		for _, f := range side {
			out = append(out, f.tests...)
		}
		slices.Sort(out)
		return out
	}
	moved := !slices.Equal(tests(was), tests(is))
	for _, f := range files {
		every := moved && (slices.Contains(was, f) || slices.Contains(is, f)) || slices.ContainsFunc(f.tests, func(t string) bool {
			return slices.ContainsFunc(strings.Fields(t), func(t string) bool { return first[t] })
		})
		for n, list := range f.funcs {
			if every && slices.ContainsFunc(list, func(t string) bool { return strings.TrimSpace(of(t)) != "" }) || slices.ContainsFunc(list, uses) {
				out[n] = true
			}
		}
	}
	return out
}

// reaches adds the macros and types that say something, or use one that does.
func reaches(files []*File, known map[string]bool, says func(text string) bool) map[string]bool {
	out := map[string]bool{}
	maps.Copy(out, known)
	for more := true; more; {
		more = false
		for _, f := range files {
			for n, list := range f.words {
				if !out[n] && slices.ContainsFunc(list, func(t string) bool {
					return says(t) || slices.ContainsFunc(strings.Fields(t), func(t string) bool { return out[t] })
				}) {
					out[n], more = true, true
				}
			}
		}
	}
	return out
}

var (
	attribute = regexp.MustCompile(`__attribute(?:__)? \( \( (.*?) \) \)|\[ \[ (.*?) \] \]`)
	computes  = regexp.MustCompile(`(^|[ ,:])(__)?(const|pure)(__)?($|[ ,])|\b(unsequenced|reproducible)\b`)
	macro     = regexp.MustCompile(`^__(attribute_)?(const|pure)(__)?$|(^|_)(CONST|PURE)(_|$|FN|FUNC)`)
)

// Fixed returns the names of functions that are declared to only compute a
// result, which a compiler may then use again instead of calling them.
func (v *View) Fixed() map[string]bool {
	if v == nil {
		return nil
	}
	v.once.Do(func() {
		says := func(text string) bool {
			return slices.ContainsFunc(attribute.FindAllStringSubmatch(text, -1), func(m []string) bool { return computes.MatchString(m[1] + m[2]) }) ||
				slices.ContainsFunc(strings.Fields(text), macro.MatchString)
		}
		words := reaches(v.files, nil, says)
		is := recall(func(text string) bool {
			return says(text) || slices.ContainsFunc(strings.Fields(text), func(t string) bool { return words[t] })
		})
		v.fixed = map[string]bool{}
		for _, f := range v.files {
			for n, list := range f.funcs {
				if slices.ContainsFunc(list, is) {
					v.fixed[n] = true
				}
			}
		}
	})
	return v.fixed
}

// Has reports whether one of the names may be that of a symbol's function.
func Has(names map[string]bool, symbol string) bool {
	if len(names) == 0 {
		return false
	}
	if names[symbol] || names[strings.TrimPrefix(symbol, "_")] {
		return true
	}
	rest := strings.TrimLeft(symbol, "_")
	if rest == symbol || !strings.HasPrefix(rest, "Z") {
		return false
	}
	nested := strings.HasPrefix(rest, "ZN")
	rest = strings.TrimLeft(rest[1:], "NKVROL")
	operator := func() bool { return rest != "" && rest[0] >= 'a' && rest[0] <= 'z' }
	if operator() {
		return names["operator"]
	}
	for first := true; rest != ""; {
		digits := len(rest) - len(strings.TrimLeft(rest, "0123456789"))
		n, _ := strconv.Atoi(rest[:digits])
		if n == 0 || digits+n > len(rest) {
			first, rest = false, rest[1:]
			continue
		}
		if names[rest[digits:digits+n]] {
			return true
		}
		if rest = rest[digits+n:]; first && nested && names["operator"] && (operator() || strings.HasPrefix(rest, "I")) {
			return true
		}
	}
	return false
}
