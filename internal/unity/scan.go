// Package unity compiles one source file of a unity file by itself, as far as
// that gives the same: the bodies of the functions in the other files are left
// out. It finds those bodies.
package unity

import (
	"regexp"
	"slices"
	"strings"
)

// Function is one that a source defines outside of classes.
type Function struct {
	Head     string // what comes before its body
	First    int    // the line where that begins
	Open     int    // the line of its {
	Close    int    // the line of its }
	from, to int    // what is between them
	Plain    bool   // nothing but its own code depends on the body
}

// Source is the text of a file, cut up.
type Source struct {
	Text      string
	Functions []Function
	tokens    []token
}

type token struct {
	text     string
	from, to int
	line     int
	apart    bool // there is a blank or a comment before it
}

func (t token) directive() bool { return t.text[0] == '#' && len(t.text) > 1 }

func (t token) name() bool { return letter(t.text[0]) && (t.text[0] < '0' || t.text[0] > '9') }

func letter(c byte) bool {
	return c == '_' || c == '$' || c|0x20 >= 'a' && c|0x20 <= 'z' || c >= '0' && c <= '9' || c >= 0x80
}

// cut returns the tokens of a text. A directive is one. It reports false if the
// text has something that it can't read.
func cut(text string) (out []token, ok bool) {
	at, line := 0, 1
	fresh, apart := true, true
	until := func(from int, end string) (int, bool) {
		i := strings.Index(text[from:], end)
		if i < 0 {
			return len(text), false
		}
		return from + i + len(end), true
	}
	for at < len(text) {
		rest, from, began := text[at:], at, line
		switch c := rest[0]; {
		case c == '\n':
			at++
			line++
			fresh, apart = true, true
			continue
		case c <= ' ':
			at++
			apart = true
			continue
		case strings.HasPrefix(rest, "\\\n"), strings.HasPrefix(rest, "\\\r\n"):
			at = from + strings.IndexByte(rest, '\n') + 1
			line++
			apart = true
			continue
		case strings.HasPrefix(rest, "//"):
			for at < len(text) && text[at] != '\n' {
				if text[at] == '\\' && at+1 < len(text) && (text[at+1] == '\n' || text[at+1] == '\r') {
					return nil, false // the comment goes on; not worth following
				}
				at++
			}
			apart = true
			continue
		case strings.HasPrefix(rest, "/*"):
			if at, ok = until(at+2, "*/"); !ok {
				return nil, false
			}
			line += strings.Count(text[from:at], "\n")
			apart = true
			continue
		case c == '#' && fresh:
			for {
				end, _ := until(at, "\n")
				l := strings.TrimRight(text[at:end], "\r\n")
				if i := strings.Index(l, "/*"); i >= 0 && !strings.Contains(l[i:], "*/") {
					return nil, false
				}
				if at = at + len(l); !strings.HasSuffix(l, "\\") {
					break
				}
				at = end
			}
			line += strings.Count(text[from:at], "\n")
		case c == '"' || c == '\'':
			if at, ok = quoted(text, at); !ok {
				return nil, false
			}
		case c >= '0' && c <= '9' || c == '.' && len(rest) > 1 && rest[1] >= '0' && rest[1] <= '9':
			for at++; at < len(text); at++ {
				b := text[at]
				sign := (b == '+' || b == '-') && strings.IndexByte("eEpP", text[at-1]) >= 0 && !strings.HasPrefix(strings.ToLower(rest), "0x")
				if !letter(b) && b != '.' && !sign && !(b == '\'' && at+1 < len(text) && letter(text[at+1])) {
					break
				}
			}
		case letter(c):
			for at++; at < len(text) && letter(text[at]); at++ {
			}
			if at < len(text) && (text[at] == '"' || text[at] == '\'') && prefix.MatchString(text[from:at]) {
				if text[at-1] != 'R' {
					at, ok = quoted(text, at)
				} else if open := strings.IndexByte(text[at:], '('); open < 0 || open > 17 {
					ok = false
				} else {
					at, ok = until(at+open, ")"+text[at+1:at+open]+`"`)
				}
				if !ok {
					return nil, false
				}
				line += strings.Count(text[from:at], "\n")
			}
		case strings.HasPrefix(rest, "::"), strings.HasPrefix(rest, "->"):
			at += 2
		case strings.HasPrefix(rest, "??"), strings.HasPrefix(rest, "<%"), strings.HasPrefix(rest, "%>"), strings.HasPrefix(rest, "%:"), strings.HasPrefix(rest, "<:"):
			return nil, false
		default:
			at++
		}
		out = append(out, token{text[from:at], from, at, began, apart})
		fresh, apart = false, false
		if text[from] == '#' {
			fresh = at >= len(text) || text[at] == '\n' || text[at] == '\r'
		}
	}
	return out, true
}

var prefix = regexp.MustCompile(`^(u8|[uUL])?R?$`)

func quoted(text string, at int) (int, bool) {
	c := text[at]
	for at++; at < len(text) && text[at] != '\n'; at++ {
		if text[at] == '\\' {
			at++
		} else if text[at] == c {
			return at + 1, true
		}
	}
	return at, false
}

var closes = map[string]string{"(": ")", "[": "]", "{": "}"}

type scanner struct {
	*Source
	at   int
	head []int // the tokens of a declaration so far. Of what is in brackets, only those
	odd  bool  // a directive is in it
}

// Scan finds the functions of a text. It reports false if the text is too
// unusual to tell.
func Scan(text string) (*Source, bool) {
	tokens, ok := cut(text)
	if !ok {
		return nil, false
	}
	s := scanner{Source: &Source{Text: text, tokens: tokens}}
	depth := 0
	for ; s.at < len(tokens); s.at++ {
		t := tokens[s.at]
		switch {
		case t.directive():
			s.odd = s.odd || len(s.head) > 0
		case t.text == ";":
			s.reset()
		case t.text == "}":
			if depth--; depth < 0 {
				return nil, false
			}
			s.reset()
		case t.text == ")" || t.text == "]":
			return nil, false
		case t.text == "(" || t.text == "[":
			s.head = append(s.head, s.at)
			if !s.skip(nil) {
				return nil, false
			}
			s.head = append(s.head, s.at)
		case t.text == "{" && s.opens():
			depth++
			s.reset()
		case t.text == "{":
			if !s.block() {
				return nil, false
			}
		default:
			s.head = append(s.head, s.at)
		}
	}
	return s.Source, true
}

func (s *scanner) reset() { s.head, s.odd = s.head[:0], false }

// skip goes to the end of brackets. at each #else, the brackets have to be as at
// the #if.
func (s *scanner) skip(directive func(token)) bool {
	var open []string
	var when []int // how many were open at each #if
	for ; s.at < len(s.tokens); s.at++ {
		t := s.tokens[s.at]
		if t.directive() {
			if directive != nil {
				directive(t)
			}
			switch kind := word(t); kind {
			case "if", "ifdef", "ifndef":
				when = append(when, len(open))
			case "else", "elif", "elifdef", "elifndef", "endif":
				n := len(when) - 1
				if n < 0 || when[n] != len(open) {
					return false
				}
				if kind == "endif" {
					when = when[:n]
				}
			}
			continue
		}
		if end := closes[t.text]; end != "" {
			open = append(open, end)
		} else if t.text == ")" || t.text == "]" || t.text == "}" {
			n := len(open) - 1
			if open[n] != t.text || len(when) > 0 && n < when[len(when)-1] {
				return false
			}
			if open = open[:n]; n == 0 {
				return len(when) == 0
			}
		}
	}
	return false
}

var kind = regexp.MustCompile(`^#\s*(\w*)`)

func word(directive token) string { return kind.FindStringSubmatch(directive.text)[1] }

func (s *scanner) words() (out []string) {
	for _, i := range s.head {
		out = append(out, s.tokens[i].text)
	}
	return out
}

// opens reports whether a { begins a scope that functions can be in.
func (s *scanner) opens() bool {
	w := s.words()
	if slices.Contains(w, "namespace") {
		return !slices.Contains(w, "=")
	}
	return len(w) == 2 && w[0] == "extern" && w[1][0] == '"'
}

// block reads what is in braces after a head.
func (s *scanner) block() bool {
	w := s.words()
	end, is := parameters(w)
	if is && initialises(w[end:]) {
		s.head = append(s.head, s.at)
		if !s.skip(nil) {
			return false
		}
		s.head = append(s.head, s.at)
		return true
	}
	open, clean := s.at, true
	if !s.skip(func(d token) { clean = clean && harmless(d) }) {
		return false
	}
	if !is {
		if len(s.head) == 0 || slices.Contains(w, "catch") {
			s.reset()
		}
		return true // a class, or an initial value: the declaration goes on
	}
	f := Function{First: s.tokens[s.head[0]].line, Open: s.tokens[open].line, Close: s.tokens[s.at].line, from: s.tokens[open].to, to: s.tokens[s.at].from}
	f.Head = strings.Join(w, " ")
	f.Plain = clean && !s.odd && plain(w) && s.attributes()
	s.Functions = append(s.Functions, f)
	s.reset()
	return true
}

var conditional = regexp.MustCompile(`^#\s*(if|ifdef|ifndef|elif|elifdef|elifndef|else|endif|error|warning|pragma\s+(GCC|clang)\s+diagnostic|pragma\s+(mark|region|endregion))\b`)

func harmless(d token) bool { return conditional.MatchString(d.text) }

var notNames = []string{"alignas", "_Alignas", "decltype", "typeof", "__typeof__", "__typeof", "__attribute__", "__attribute", "__declspec", "noexcept", "throw", "explicit", "sizeof", "requires", "asm", "__asm__", "__asm", "catch", "if", "while", "for", "switch", "return"}

// parameters returns where the words after a function's parameters begin, if
// it's the head of one.
func parameters(w []string) (end int, is bool) {
	angle, operator := 0, slices.Index(w, "operator")
	for i := 0; i < len(w); i++ {
		switch {
		case operator >= 0 && i < operator:
			if w[i] == "=" {
				return 0, false
			}
		case operator >= 0 && i == operator:
		case w[i] == "(" && i == operator+1 && operator >= 0:
			i++ // operator()
		case w[i] == "(":
			if angle <= 0 && (operator >= 0 || i > 0 && letter(w[i-1][0]) && !slices.Contains(notNames, w[i-1]) || i > 0 && w[i-1] == ">") {
				return i + 2, trailing(w[i+2:])
			}
			i++
		case w[i] == "[":
			i++
		case operator >= 0:
		case w[i] == "=":
			return 0, false
		case w[i] == "<":
			angle++
		case w[i] == ">":
			angle--
		}
	}
	return 0, false
}

// trailing reports whether the words can stand between a function's parameters and its body.
func trailing(w []string) bool {
	for i := 0; i < len(w); i++ {
		switch w[i] {
		case "->", ":":
			return true
		case "const", "volatile", "&", "override", "final", "try", "requires":
		case "noexcept", "throw", "__attribute__":
			if i+1 < len(w) && w[i+1] == "(" {
				i += 2
			}
		case "[":
			i++
		default:
			return false
		}
	}
	return true
}

// initialises reports whether a { after these words belongs to a member that a constructor sets.
func initialises(w []string) bool {
	i := slices.Index(w, ":")
	return i >= 0 && !slices.Contains(w[:i], "->") && w[len(w)-1] != ")" && w[len(w)-1] != "}"
}

var never = []string{"template", "inline", "__inline", "__inline__", "__forceinline", "constexpr", "consteval", "constinit", "friend", "requires", "concept",
	"typedef", "using", "try", "asm", "__asm__", "__asm", "__declspec", "__extension__", "export", "module", "import", "_Pragma", "__pragma"}

var harmlessAttributes = []string{"[", "]", "(", ")", ",", "::", "gnu", "clang", "noreturn", "_Noreturn", "__noreturn__", "nodiscard", "maybe_unused", "unused", "__unused__", "deprecated", "__deprecated__",
	"visibility", "__visibility__", "format", "__format__", "printf", "__printf__", "warn_unused_result", "__warn_unused_result__", "nonnull", "__nonnull__", "noinline", "__noinline__"}

// attributes reports whether none of the head can make a difference to others.
func (s *scanner) attributes() bool {
	for i, at := range s.head {
		t := s.tokens[at]
		is := strings.HasPrefix(t.text, "__attribute") || t.text == "[" && s.tokens[at+1].text == "["
		if !is {
			continue
		}
		from := i
		if t.text != "[" {
			from++
		}
		if from+1 >= len(s.head) {
			return false
		}
		for _, in := range s.tokens[s.head[from]:s.head[from+1]] {
			if !slices.Contains(harmlessAttributes, in.text) && in.text[0] != '"' && (in.text[0] < '0' || in.text[0] > '9') {
				return false
			}
		}
	}
	return true
}

// plain reports whether nothing else can depend on the body of a function with this head.
func plain(w []string) bool {
	if slices.ContainsFunc(w, func(s string) bool { return slices.Contains(never, s) }) {
		return false
	}
	arrow := slices.Index(w, "->")
	if slices.Contains(w, "auto") && arrow < 0 {
		return false
	}
	return true
}

// skeleton is what other files see of the source, if the bodies of the
// functions at these places don't count.
func (s *Source) skeleton(without func(i int) bool) string {
	var b strings.Builder
	n := 0
	for _, t := range s.tokens {
		for n < len(s.Functions) && t.from >= s.Functions[n].to {
			n++
		}
		if n < len(s.Functions) && t.from >= s.Functions[n].from && without(n) {
			continue
		}
		closes := n > 0 && t.from == s.Functions[n-1].to && without(n-1)
		if t.apart && !closes {
			b.WriteByte(' ')
		}
		if b.WriteString(t.text); t.directive() {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// Without returns the text with another body for the functions at these places. The
// lines keep their numbers.
func (s *Source) Without(body string, which func(i int) bool) string {
	var b strings.Builder
	at := 0
	for i, f := range s.Functions {
		if which(i) {
			b.WriteString(s.Text[at:f.from])
			b.WriteString(body)
			b.WriteString(strings.Repeat("\n", strings.Count(s.Text[f.from:f.to], "\n")))
			at = f.to
		}
	}
	b.WriteString(s.Text[at:])
	return b.String()
}
