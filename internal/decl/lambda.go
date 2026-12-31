package decl

import (
	"cmp"
	"slices"
)

// Lambda returns what leads to the lambda at a place, and the lambda itself, or
// the macro that makes it. Without a column, all of the line counts if it has
// several.
func (s *Source) Lambda(line, col int) (head, body string) {
	first, _ := slices.BinarySearchFunc(s.tokens, token{"", line, col}, func(t, at token) int {
		return cmp.Or(cmp.Compare(t.line, at.line), cmp.Compare(t.col, at.col))
	})
	if first == len(s.tokens) || s.tokens[first].line != line {
		return "", ""
	}
	from, to := first, 0
	if col == 0 {
		for i := first; i < len(s.tokens) && s.tokens[i].line == line; i++ {
			if s.introduces(i) {
				if to == 0 {
					from = i
				} else {
					from = first
				}
				to = s.bodyEnd(i)
			}
		}
	} else if s.tokens[first].text == "]" { // that is what gcc says
		for from > 0 && !s.introduces(from) {
			from--
		}
		to = s.bodyEnd(from)
	} else if s.introduces(first) {
		to = s.bodyEnd(first)
	}
	if to == 0 {
		to = s.callEnd(first)
	}
	head = s.write(s.begins[from], from)
	for b := s.inner[from]; b > 0; b = s.blocks[b].in {
		head = s.write(s.blocks[b].head, s.blocks[b].from) + " { " + head
	}
	return head, s.write(from, to)
}

// introduces reports whether a token is the [ that a lambda begins with.
func (s *Source) introduces(i int) bool {
	if s.tokens[i].text != "[" || i+1 < len(s.tokens) && s.tokens[i+1].text == "[" {
		return false
	}
	if i == 0 {
		return true
	}
	t := s.tokens[i-1].text
	if slices.Contains([]string{"return", "co_return", "co_yield", "co_await", "throw", "else", "do"}, t) {
		return true
	}
	c := t[len(t)-1]
	return !letter(c) && c != ')' && c != ']' && c != '[' && c != '"'
}

// closed returns the token after a block.
func (s *Source) closed(brace int) int {
	i := slices.IndexFunc(s.blocks[1:], func(b block) bool { return b.from == brace })
	return min(s.blocks[i+1].to+1, len(s.tokens))
}

func (s *Source) bodyEnd(i int) int {
	for depth := 0; i < len(s.tokens); i++ {
		switch t := s.tokens[i].text; {
		case t == "(" || t == "[":
			depth++
		case t == ")" || t == "]":
			depth--
		case t == "{" && depth == 0:
			return s.closed(i)
		}
	}
	return i
}

func (s *Source) callEnd(i int) int {
	depth := 0
	for line := s.tokens[i].line; i < len(s.tokens); i++ {
		t := s.tokens[i]
		switch {
		case t.text == "{" && depth == 0:
			return s.closed(i)
		case depth == 0 && (t.text == ";" || t.line != line):
			return i
		case t.text == "(":
			depth++
		case t.text == ")":
			depth--
		}
		line = t.line
	}
	return i
}
