package decl

import (
	"slices"
	"strings"
)

// Block is where a function declares a static variable that shares its name
// with others of the function.
type Block struct {
	Around string // the conditions, loops and labels that lead only there
	Own    string // what is in the block, without the blocks of the others
}

var lasting = []string{"static", "thread_local", "_Thread_local", "__thread"}

// Blocks finds static variables by their lines. For one that comes from a macro,
// Own is the line. It returns nil if a line isn't there.
func Blocks(text, name string, lines []int) []Block {
	type token struct {
		text string
		line int
	}
	type block struct{ head, from, to, in int }
	type place struct {
		at, in int
		macro  bool
	}
	var tokens []token
	for line := 1; text != ""; {
		t, n := next(text)
		if t != " " && t != "\n" {
			tokens = append(tokens, token{text[:n], line})
		}
		line += strings.Count(text[:n], "\n")
		text = text[n:]
	}
	blocks, in, begins := []block{{0, 0, len(tokens), -1}}, 0, 0
	inner := make([]int, len(tokens)) // the block that each token is in
	var parens []int
	depth := 0
	for i, t := range tokens {
		inner[i] = in
		switch t.text {
		case "(":
			depth++
		case ")":
			depth--
		case "{":
			blocks = append(blocks, block{begins, i, len(tokens), in})
			parens, in, depth, begins = append(parens, depth), len(blocks)-1, 0, i+1
		case "}":
			if in > 0 {
				blocks[in].to, in = i, blocks[in].in
				depth, parens = parens[len(parens)-1], parens[:len(parens)-1]
			}
			begins = i + 1
		case ";":
			if depth <= 0 {
				begins = i + 1
			}
		}
	}
	declared := func(i int) bool {
		if tokens[i].text != name {
			return false
		}
		for i--; i >= 0 && !slices.Contains([]string{";", "{", "}"}, tokens[i].text); i-- {
			if slices.Contains(lasting, tokens[i].text) {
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
	whole := func(i int) int { return i }
	var out []Block
	for n, p := range places {
		var b Block
		for a := p.in; a > 0; a = blocks[a].in {
			if slices.ContainsFunc(places, func(o place) bool { return !holds(a, o) }) {
				b.Around = write(blocks[a].head, blocks[a].from, whole) + " { " + b.Around
			}
		}
		if p.macro {
			end := p.at
			for end < len(tokens) && tokens[end].line == tokens[p.at].line {
				end++
			}
			b.Own = write(p.at, end, whole)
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
