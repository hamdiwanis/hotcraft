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

// Blocks finds static variables or classes by their lines. For one that comes from a macro,
// Own is the line, and what the macros in it stand for if it has several. It
// returns nil if a line isn't there.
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
		first := slices.IndexFunc(tokens, func(t token) bool { return t.line == l })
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
			end := p.at
			for end < len(tokens) && tokens[end].line == tokens[p.at].line {
				end++
			}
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
					} else if o.macro && tokens[i].line == tokens[o.at].line {
						return i + 1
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
