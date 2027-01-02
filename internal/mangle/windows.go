package mangle

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// lambdaName is how Microsoft's compiler, and clang in its place, name a lambda. Microsoft's
// uses a hash instead of a number.
var lambdaName = regexp.MustCompile(`^<lambda_(\d+|[0-9a-f]{32})>$`)

const lambdaKind = "<lambda_"

// hashes has the hashes by the numbers that stand for them.
var hashes sync.Map

func lambdaNumber(s string) (n int, err error) {
	if len(s) < 32 {
		return strconv.Atoi(s)
	}
	v, err := strconv.ParseUint(s[:15], 16, 64)
	n = int(v | 1<<60)
	if is, ok := hashes.LoadOrStore(n, s); ok && is != s {
		err = strconv.ErrRange
	}
	return n, err
}

func lambdaText(n int) string {
	if s, ok := hashes.Load(n); ok {
		return lambdaKind + s.(string) + ">"
	}
	return lambdaKind + strconv.Itoa(n) + ">"
}

// parseWindows reads a symbol as Microsoft's compiler writes it.
func parseWindows(symbol string) (s *Symbol, err error) {
	s = &Symbol{Text: symbol}
	if !strings.Contains(symbol, lambdaKind) {
		return s, nil
	}
	p := &windows{parser: parser{s: symbol, i: strings.IndexByte(symbol, '?'), out: s}}
	if p.i < 0 {
		return s, nil
	}
	defer p.recover(&s, &err)
	s.Body, s.In = p.symbol()
	if p.i < len(symbol) && !strings.ContainsRune(".@#$", rune(symbol[p.i])) {
		p.fail("unexpected text")
	}
	return s, nil
}

type windows struct {
	parser
	names []name // that digits stand for
	full  []name // what was written as a digit, by its place
}

// name is a part of a longer name.
type name struct {
	text   string
	at     int
	lambda bool
	scope  string // of a lambda
}

// keep has the next digit stand for a name.
func (p *windows) keep(n name) {
	for _, k := range p.names {
		if k.text == n.text {
			return
		}
	}
	if len(p.names) < 10 {
		p.names = append(p.names, n)
	}
}

// spelled returns the text from a place up to here, with names instead of digits.
func (p *windows) spelled(from int) string {
	var b strings.Builder
	for _, n := range p.full {
		if n.at >= from {
			b.WriteString(p.s[from:n.at] + n.text + "@")
			from = n.at + 1
		}
	}
	return b.String() + p.s[from:p.i]
}

func (p *windows) next() byte {
	if p.i >= len(p.s) {
		p.fail("too short")
	}
	p.i++
	return p.s[p.i-1]
}

func (p *windows) has(s string) bool {
	if !strings.HasPrefix(p.s[p.i:], s) {
		return false
	}
	p.i += len(s)
	return true
}

func (p *windows) is(chars string) bool {
	return p.i < len(p.s) && strings.IndexByte(chars, p.s[p.i]) >= 0
}

func (p *windows) until(c byte) string {
	n := strings.IndexByte(p.s[p.i:], c)
	if n < 0 {
		p.fail("too short")
	}
	p.i += n + 1
	return p.s[p.i-n-1 : p.i-1]
}

// symbol reads what begins with a question mark. It returns the lambda whose operator() it is, and
// the symbol of the function that it is in.
func (p *windows) symbol() (body *Unnamed, in string) {
	defer p.enter()()
	if p.next() != '?' {
		p.fail("no symbol")
	}
	if !p.has("?") {
		p.fragment()
		_, in = p.scope()
		p.kind()
		return nil, in
	}
	switch {
	case p.has("$"):
		operator := p.template()
		first, in := p.scope()
		p.kind()
		if operator == "R" {
			return first, in
		}
		return nil, in
	case p.has("R"):
		body, in = p.scope()
	case p.has("_R0"):
		p.kindOf()
		p.has("@8")
		return nil, ""
	case p.has("_R1"):
		for range 4 {
			p.number()
		}
		_, in = p.scope()
		p.has("8")
		return nil, in
	case p.has("_R4"):
		_, in = p.scope()
	case p.has("_R2"), p.has("_R3"):
		_, in = p.scope()
		p.has("8")
		return nil, in
	case p.has("__E"), p.has("__F"): // sets up a variable, or ends it
		if p.is("?") {
			p.symbol()
			p.has("@@")
		} else {
			p.fragment()
			_, in = p.scope()
		}
	default:
		if c := p.next(); c == '_' {
			if p.next() == '_' {
				p.next()
			}
		}
		_, in = p.scope()
	}
	p.kind()
	return body, in
}

// scope reads what a name is in, up to the end of that. It returns the first part if that is a lambda.
func (p *windows) scope() (first *Unnamed, in string) {
	for n := 0; !p.has("@"); n++ {
		u, of := p.fragment()
		if n == 0 {
			first = u
		}
		if in == "" {
			in = of
		}
	}
	return first, in
}

// fragment reads a part of a name. For a function, it returns the symbol of that.
func (p *windows) fragment() (u *Unnamed, in string) {
	var err error
	if p.is("0123456789") {
		i := int(p.next() - '0')
		if i >= len(p.names) {
			p.fail("no such name")
		}
		n := p.names[i]
		p.full = append(p.full, name{text: n.text, at: p.i - 1})
		if n.lambda {
			from := p.i
			if p.inFunction() {
				_, in = p.fragment()
			}
			if p.spelled(from) != n.scope {
				p.fail("two lambdas with one name")
			}
		}
		return nil, in
	}
	if !p.has("?") {
		from := p.i
		text := p.until('@')
		m := lambdaName.FindStringSubmatch(text)
		if m == nil {
			p.keep(name{text: text})
			return nil, ""
		}
		u = &Unnamed{Kind: lambdaKind}
		if u.Number, err = lambdaNumber(m[1]); err != nil {
			p.fail("a number")
		}
		place := len(p.names)
		p.keep(name{text: text, lambda: true})
		p.out.parts = append(p.out.parts, part{from: from, to: p.i - 1, unnamed: u})
		start, inner := p.i, len(p.out.parts)
		if p.inFunction() {
			u.scope = p.node(start, inner, func() { _, in = p.fragment() })
		}
		if place < len(p.names) {
			p.names[place].scope = p.spelled(start)
		}
		return u, in
	}
	switch {
	case p.has("$"):
		from := p.i - 2
		p.template()
		p.keep(name{text: p.s[from:p.i]})
		return nil, ""
	case p.is("A") && !p.local():
		p.keep(name{text: "?" + p.until('@')})
		return nil, ""
	}
	if !p.has("*") {
		p.number()
	}
	if !p.has("?") {
		p.fail("no function")
	}
	from := p.i
	if p.is("?") {
		p.symbol()
	} else { // in C, such as main
		p.until('@')
		p.i--
	}
	return nil, p.s[from:p.i]
}

// inFunction reports whether the next part of a name is a function.
func (p *windows) inFunction() bool {
	if !p.is("?") || p.i+1 == len(p.s) {
		return false
	}
	p.i++
	defer func() { p.i-- }()
	return p.is("*0123456789BCDEFGHIJKLMNOP") || p.is("A") && p.local()
}

// local reports whether a number of a block comes next, and not the name of an unnamed namespace.
func (p *windows) local() bool {
	i := p.i
	for i < len(p.s) && p.s[i] >= 'A' && p.s[i] <= 'P' {
		i++
	}
	return strings.HasPrefix(p.s[i:], "@?")
}

// node returns what read goes past, with the unnamed types in it.
func (p *windows) node(from, place int, read func()) *node {
	read()
	n, at := &node{}, from
	for _, k := range p.out.parts[place:] {
		n.kids = append(n.kids, leaf(p.s[at:k.from]), &node{num: k.unnamed})
		at = k.to
	}
	n.kids = append(n.kids, leaf(p.s[at:p.i]))
	return n
}

// template reads the name and the arguments of a template. For an operator it returns which one.
func (p *windows) template() (operator string) {
	names := p.names
	defer func() { p.names = names }()
	p.names = nil
	if p.has("?") {
		from := p.i
		if p.next() == '_' && p.next() == '_' {
			p.next()
		}
		operator = p.s[from:p.i]
	} else {
		p.keep(name{text: p.until('@')})
	}
	for !p.has("@") {
		p.argument()
	}
	return operator
}

func (p *windows) argument() {
	switch {
	case p.has("$$V"), p.has("$$Z"), p.has("$$$V"), p.has("$S"):
	case p.has("$0"):
		p.number()
	case p.has("$1"), p.has("$E"):
		if p.is("?") {
			p.symbol()
		} else {
			p.until('@')
		}
	case p.has("$M"):
		p.kindOf()
		p.argument()
	default:
		p.kindOf()
	}
}

func (p *windows) number() {
	p.has("?")
	if p.is("0123456789") {
		p.i++
		return
	}
	for p.is("ABCDEFGHIJKLMNOP") {
		p.i++
	}
	if !p.has("@") {
		p.fail("a number")
	}
}

// kind reads what a symbol is: a function or a variable, and its type.
func (p *windows) kind() {
	c := p.next()
	switch {
	case c == '9':
	case c == '8':
	case c >= '0' && c <= '5':
		p.kindOf()
		p.qualified()
	case c == '6' || c == '7': // a table, and for which base class
		p.qualified()
		for !p.has("@") {
			p.scope()
		}
	case c == 'Y' || c == 'Z':
		p.function()
	case c == '$' && p.is("012345"): // moves this by what the object says
		p.i++
		p.number()
		p.number()
		p.qualified()
		p.function()
	case c >= 'A' && c <= 'X':
		switch how := (c - 'A') % 8 / 2; how {
		case 1:
		case 3:
			p.number()
			fallthrough
		default:
			p.qualified()
		}
		p.function()
	default:
		p.fail("unknown symbol")
	}
}

// qualified reads whether something is constant or volatile, and how pointers to it are.
func (p *windows) qualified() {
	for p.is("EFGHI") {
		p.i++
	}
	if !p.is("ABCD") {
		p.fail("no qualifiers")
	}
	p.i++
}

func (p *windows) function() {
	p.next() // how it is called
	if !p.has("@") {
		p.kindOf()
	}
	if !p.has("X") {
		for !p.has("@") {
			if p.has("Z") {
				break
			}
			p.kindOf()
		}
	}
	if !p.has("_E") && !p.has("Z") {
		p.fail("no end of the parameters")
	}
}

// kindOf reads a type.
func (p *windows) kindOf() {
	defer p.enter()()
	c := p.next()
	switch {
	case c >= '0' && c <= '9', strings.IndexByte("CDEFGHIJKMNOX", c) >= 0:
	case c == '_':
		p.next()
	case c == '?':
		if p.is("<0123456789") { // auto
			p.scope()
			return
		}
		p.qualified()
		p.kindOf()
	case c == 'A' || c == 'B' || c >= 'P' && c <= 'S':
		p.pointer()
	case c == 'T' || c == 'U' || c == 'V':
		p.scope()
	case c == 'W':
		p.next()
		p.scope()
	case c == 'Y':
		p.array()
	case c == '$' && p.has("$"):
		switch {
		case p.has("Q"), p.has("R"):
			p.pointer()
		case p.has("A6"):
			p.function()
		case p.has("A8@@"):
			p.qualified()
			p.function()
		case p.has("B"):
			p.kindOf()
		case p.has("C"):
			p.qualified()
			p.kindOf()
		case p.has("T"):
		default:
			p.fail("unknown type")
		}
	default:
		p.fail("unknown type")
	}
}

func (p *windows) array() {
	dimensions := int(p.next()) - '0'
	if dimensions < 0 {
		dimensions = 1
	}
	for range dimensions + 1 {
		p.number()
	}
	p.kindOf()
}

func (p *windows) pointer() {
	for p.is("EFI") {
		p.i++
	}
	switch {
	case p.has("6"):
		p.function()
	case p.has("8"):
		p.scope()
		p.qualified()
		p.function()
	case p.is("QRST"): // to a member
		p.i++
		p.scope()
		p.kindOf()
	default:
		p.qualified()
		p.kindOf()
	}
}
