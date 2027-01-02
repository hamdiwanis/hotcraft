package decl

import (
	"cmp"
	"slices"
	"strings"
)

// Block is where a function declares a static variable or a class that shares its
// name with others of the function.
type Block struct {
	Around string // the conditions, loops and labels that lead only there
	Own    string // what is in the block, without the blocks of the others
}

// What comes before the names that Blocks finds.
var (
	Static = []string{"static", "thread_local", "_Thread_local", "__thread"}
	Class  = []string{"struct", "class", "union"}
)

// Source is the text of a file, taken apart.
type Source struct {
	tokens []token
	blocks []block
	inner  []int // the block that each token is in
	begins []int // where the statement of each token begins
	words  map[string]bool
}

type token struct {
	text      string
	line, col int
}

type block struct{ head, from, to, in int }

// Scan reads C or C++.
func Scan(text string) *Source {
	s := &Source{}
	for line, col := 1, 1; text != ""; {
		t, n := next(text)
		if t != " " && t != "\n" {
			s.tokens = append(s.tokens, token{text[:n], line, col})
		}
		if i := strings.LastIndex(text[:n], "\n"); i >= 0 {
			line, col = line+strings.Count(text[:n], "\n"), n-i
		} else {
			col += n
		}
		text = text[n:]
	}
	s.blocks = []block{{0, 0, len(s.tokens), -1}}
	in, begins, depth := 0, 0, 0
	var parens []int
	for i, t := range s.tokens {
		s.inner, s.begins = append(s.inner, in), append(s.begins, begins)
		switch t.text {
		case "(":
			depth++
		case ")":
			depth--
		case "{":
			s.blocks = append(s.blocks, block{begins, i, len(s.tokens), in})
			parens, in, depth, begins = append(parens, depth), len(s.blocks)-1, 0, i+1
		case "}":
			if in > 0 {
				s.blocks[in].to, in = i, s.blocks[in].in
				depth, parens = parens[len(parens)-1], parens[:len(parens)-1]
			}
			begins = i + 1
		case ";":
			if depth <= 0 {
				begins = i + 1
			}
		}
	}
	return s
}

func (s *Source) write(from, to int) string {
	var out []string
	for _, t := range s.tokens[from:to] {
		out = append(out, t.text)
	}
	return strings.Join(out, " ")
}

// macros returns the definitions in this file of the macros that some tokens use.
func (s *Source) macros(tokens []token) (out string) {
	seen := map[string]bool{}
	for n := 0; n < len(tokens); n++ {
		name := tokens[n].text
		if seen[name] {
			continue
		}
		seen[name] = true
		for i := 2; i < len(s.tokens); i++ {
			if s.tokens[i].text != name || s.tokens[i-1].text != "define" || s.tokens[i-2].text != "#" {
				continue
			}
			end := i + 1
			for end < len(s.tokens) && (s.tokens[end].line == s.tokens[end-1].line || s.tokens[end-1].text == "\\") {
				end++
			}
			out += " # " + s.write(i, end)
			tokens = append(slices.Clone(tokens), s.tokens[i+1:end]...)
		}
	}
	return out
}

// Before returns what comes before a place in its statement, and what leads to
// that: the heads of the blocks that it is in.
func (s *Source) Before(line, col int) string {
	i, _ := slices.BinarySearchFunc(s.tokens, token{"", line, col}, func(t, at token) int {
		return cmp.Or(cmp.Compare(t.line, at.line), cmp.Compare(t.col, at.col))
	})
	if i == len(s.tokens) {
		return ""
	}
	out := s.write(s.begins[i], i)
	for a := s.inner[i]; a > 0; a = s.blocks[a].in {
		out = s.write(s.blocks[a].head, s.blocks[a].from) + " { " + out
	}
	return out
}

// Has reports whether a word is in the source.
func (s *Source) Has(word string) bool {
	if s.words == nil {
		s.words = map[string]bool{}
		for _, t := range s.tokens {
			s.words[t.text] = true
		}
	}
	return s.words[word]
}

// Statement returns what begins on a line, up to the end of the last macro call
// there, what leads to it, and the line where it ends. That is 0 if nothing begins.
func (s *Source) Statement(line int) (text, around string, last int) {
	from := s.first(line)
	if from < 0 {
		return "", "", 0
	}
	to := s.end(from)
	around = s.lead(from)
	for a := s.inner[from]; a > 0; a = s.blocks[a].in {
		if s.blocks[a].in > 0 { // or else it is the function
			around = s.write(s.blocks[a].head, s.blocks[a].from) + " { " + around
		}
	}
	return s.write(from, to), around, s.tokens[to-1].line
}

func (s *Source) first(line int) int {
	return slices.IndexFunc(s.tokens, func(t token) bool { return t.line == line })
}

// end returns where what begins with a token ends: with its line, or later if a
// macro call or an expression goes on.
func (s *Source) end(from int) int {
	depth := 0
	for i := from; i < len(s.tokens); i++ {
		t := s.tokens[i]
		switch t.text {
		case "(", "[":
			depth++
		case ")", "]":
			depth--
		}
		if depth > 0 || i+1 == len(s.tokens) || s.tokens[i+1].line == t.line {
			continue
		}
		next := s.tokens[i+1].text
		if slices.Contains([]string{";", "{", "}", ":"}, t.text) || slices.Contains([]string{"#", "{", "}"}, next) || t.text == ")" && letter(next[0]) {
			return i + 1
		}
	}
	return len(s.tokens)
}

// lead returns the conditions, loops and labels without braces right before a token.
func (s *Source) lead(at int) string {
	from := at
	for from > s.begins[at] {
		i := from - 1
		switch t := s.tokens[i].text; {
		case t == "else" || t == "do":
			from = i
			continue
		case t == ")":
			for depth := 0; i >= s.begins[at]; i-- {
				if t := s.tokens[i].text; t == ")" {
					depth++
				} else if t == "(" {
					depth--
				}
				if depth == 0 {
					break
				}
			}
			for i--; i > s.begins[at] && s.tokens[i].text == "constexpr"; {
				i--
			}
			if i >= s.begins[at] && slices.Contains([]string{"if", "for", "while", "switch"}, s.tokens[i].text) {
				from = i
				continue
			}
		case t == ":":
			for i--; i > s.begins[at] && !slices.Contains([]string{"case", "default"}, s.tokens[i].text); {
				i--
			}
			from = max(i, s.begins[at])
		}
		break
	}
	return s.write(from, at)
}

// Blocks finds static variables or classes by their lines. For one that comes from
// a macro, Own is the statement, and what the macros in it stand for if its line has
// several. It returns nil if a line isn't there.
func (s *Source) Blocks(kind []string, name string, lines []int) []Block {
	type place struct {
		at, in int
		macro  bool
	}
	tokens, blocks, inner := s.tokens, s.blocks, s.inner
	declared := func(i int) bool {
		if tokens[i].text != name {
			return false
		}
		for i--; i >= 0 && !slices.Contains([]string{";", "{", "}"}, tokens[i].text); i-- {
			if slices.Contains(kind, tokens[i].text) {
				return true
			}
		}
		return false
	}
	var places []place
	for _, l := range lines {
		first := s.first(l)
		if first < 0 {
			return nil
		}
		p := place{first, inner[first], true}
		for i := first; i < len(tokens) && tokens[i].line == l; i++ {
			if declared(i) && !slices.ContainsFunc(places, func(p place) bool { return p.at == i && !p.macro }) {
				p = place{i, inner[i], false}
				break
			}
		}
		places = append(places, p)
	}
	holds := func(b int, p place) bool { return b == 0 || blocks[b].from < p.at && p.at < blocks[b].to }
	write := func(from, to int, skip func(i int) int) string {
		var out []string
		for i := from; i < to; i++ {
			if n := skip(i); n > i {
				i = n - 1
				continue
			}
			out = append(out, tokens[i].text)
		}
		return strings.Join(out, " ")
	}
	var out []Block
	for n, p := range places {
		var b Block
		for a := p.in; a > 0; a = blocks[a].in {
			if slices.ContainsFunc(places, func(o place) bool { return !holds(a, o) }) {
				b.Around = s.write(blocks[a].head, blocks[a].from) + " { " + b.Around
			}
		}
		if p.macro {
			end := s.end(p.at)
			b.Around += s.lead(p.at)
			b.Own = s.write(p.at, end)
			for m, o := range places {
				if m != n && tokens[o.at].line == tokens[p.at].line {
					b.Own += s.macros(tokens[p.at:end])
					break
				}
			}
		} else {
			b.Own = write(blocks[p.in].from, blocks[p.in].to, func(i int) int {
				for m, o := range places {
					if m == n {
						continue
					} else if o.macro && i == o.at {
						return s.end(i)
					}
					for a := o.in; a > 0; a = blocks[a].in {
						if a != p.in && !holds(a, p) && blocks[a].head <= i && i <= blocks[a].to {
							return blocks[a].to + 1
						}
					}
				}
				return i
			})
		}
		out = append(out, b)
	}
	return out
}

// Inside returns the lines on which the function that begins on a line declares
// what Blocks finds, or nil if that isn't clear.
func (s *Source) Inside(kind []string, name string, line int) (lines []int) {
	first := slices.IndexFunc(s.blocks[1:], func(b block) bool { return s.tokens[b.from].line >= line }) + 1
	if first == 0 {
		return nil
	}
	body := s.blocks[first]
	for _, b := range s.blocks[first+1:] {
		if b.from > body.to && s.tokens[b.from].line == s.tokens[body.from].line {
			return nil // several in a line
		}
	}
	found := false
	for i := body.from; i < body.to; i++ {
		switch t := s.tokens[i]; {
		case t.text == ";" || t.text == "{" || t.text == "}":
			found = false
		case slices.Contains(kind, t.text):
			found = true
		case found && t.text == name:
			lines, found = append(lines, t.line), false
		}
	}
	return lines
}
