package unity

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// File is a unity file: one that only includes sources.
type File struct {
	Includes []Include
	end      string // what comes after the last one
	line     int    // where that begins
}

// Include is where it includes one.
type Include struct {
	Path   string // as it is written there
	before string // what comes between the last one and this
	line   int
}

var (
	source  = regexp.MustCompile(`^#\s*include\s*"([^"]*\.(?:c|cc|cp|cxx|cpp|CPP|c\+\+|C))"`)
	setting = regexp.MustCompile(`^#\s*(define|undef|include|pragma\s+(GCC|clang)\s+diagnostic)\b`)
)

// Read cuts up a unity file. It reports false if the text is anything else, or if
// more than its order decides what it includes.
func Read(text string) (*File, bool) {
	tokens, ok := cut(text)
	if !ok {
		return nil, false
	}
	f := &File{line: 1}
	at := 0
	for _, t := range tokens {
		if !t.directive() || !setting.MatchString(t.text) {
			return nil, false
		}
		if m := source.FindStringSubmatch(t.text); m != nil {
			f.Includes = append(f.Includes, Include{m[1], text[at:t.from], f.line})
			at, f.line = t.to, t.line
		}
	}
	f.end = text[at:]
	return f, len(f.Includes) > 1
}

// Mark is a function that isn't there. What calls it has no body of its own.
const Mark = "hotcraft_left_out"

// Body is what takes the place of the bodies that are left out.
const Body = " " + Mark + "(); "

const declaration = "#ifdef __cplusplus\nextern \"C\"\n#endif\nvoid " + Mark + "(void) __attribute__((noreturn));\n"

func at(line int, file string) string { return fmt.Sprintf("#line %d %s\n", line, strconv.Quote(file)) }

// Start returns what a compiler reads before one of the sources. others has a
// file for each source, without the bodies.
func (f *File) Start(name string, n int, others []string) string {
	var b strings.Builder
	b.WriteString(declaration)
	for i, in := range f.Includes[:n+1] {
		b.WriteString(at(in.line, name) + in.before + "\n")
		if i < n {
			fmt.Fprintf(&b, "#include %q\n", others[i])
		}
	}
	return b.String()
}

// End returns what it reads after that one.
func (f *File) End(name string, n int, others []string) string {
	var b strings.Builder
	for i, in := range f.Includes[n+1:] {
		b.WriteString("\n" + at(in.line, name) + in.before + "\n")
		fmt.Fprintf(&b, "#include %q", others[n+1+i])
	}
	b.WriteString("\n" + at(f.line, name) + f.end + "\n")
	return b.String()
}

// Outline returns the text of a source without the bodies. Warnings about that don't count.
func Outline(s *Source, path string, which func(i int) bool) string {
	return "#pragma GCC system_header\n" + at(1, path) + s.Without(Body, which)
}

// Split returns the part of a source that only has headers, and the rest.
func Split(s *Source, path string) (start, rest string) {
	n := preamble(s)
	return at(1, path) + s.Text[:n], at(1+strings.Count(s.Text[:n], "\n"), path) + s.Text[n:]
}

var (
	inQuotes = regexp.MustCompile(`^(#\s*include\s*")([^"]+)"`)
	unclear  = regexp.MustCompile(`^#\s*(include_next|import|embed|include\s*[^"<\s]|(el)?if.*(__has_include|__has_embed))`)
)

// Absolute returns the text with full names for the headers that a compiler finds
// next to the source. It reports false if it's unclear what it includes.
func Absolute(s *Source, dir string, exists func(path string) bool) (*Source, bool) {
	text, ok := []byte(nil), true
	last := 0
	for _, t := range s.tokens {
		if !t.directive() {
			continue
		}
		ok = ok && !unclear.MatchString(t.text)
		if m := inQuotes.FindStringSubmatchIndex(t.text); m != nil {
			if path := dir + t.text[m[4]:m[5]]; t.text[m[4]] != '/' && exists(path) {
				text = append(append(text, s.Text[last:t.from+m[4]]...), path...)
				last = t.from + m[5]
			}
		}
	}
	if !ok {
		return nil, false
	}
	return Scan(string(append(text, s.Text[last:]...)))
}

var unusual = []string{"__INCLUDE_LEVEL__", "__BASE_FILE__", "__TIMESTAMP__"}

// Unusual returns a macro in the text that says how the compiler came to it, or "".
func (s *Source) Unusual() string {
	for _, w := range unusual {
		if slices.ContainsFunc(s.tokens, func(t token) bool { return strings.Contains(t.text, w) }) {
			return w
		}
	}
	return ""
}

// preamble returns where the headers end that a source begins with.
func preamble(s *Source) int {
	end, depth := 0, 0
	for _, t := range s.tokens {
		if !t.directive() {
			break
		}
		switch word(t) {
		case "if", "ifdef", "ifndef":
			depth++
		case "endif":
			depth--
		case "pragma":
			if !harmless(t) {
				return end
			}
		}
		if depth == 0 {
			if end = t.to; end < len(s.Text) && s.Text[end] == '\n' {
				end++
			}
		}
	}
	return end
}
