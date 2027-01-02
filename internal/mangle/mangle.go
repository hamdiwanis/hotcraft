// Package mangle finds the types without a name in a C++ symbol: lambdas, and
// unnamed structs and enums. Compilers number them, and any edit can change
// the numbers.
package mangle

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Unnamed is a type without a name, where a symbol mentions it.
type Unnamed struct {
	Kind   string // "Ul", "Ut" or "Ub" by the C++ ABI. "$_" and "._anon_" are a compiler's own, for any type
	Number int

	scope, params *node
}

// Symbol is a parsed symbol.
type Symbol struct {
	Text    string
	In      string   // the symbol of the function that this is in, or ""
	Body    *Unnamed // the lambda whose operator() this is, or nil
	Generic bool     // and that is a template

	parts []part
}

// part is where a symbol has an unnamed type, or another symbol: gcc names a
// coroutine's frame after its function.
type part struct {
	from, to int
	unnamed  *Unnamed
	symbol   *Symbol
}

// Unnamed lists the unnamed types. One that the symbol refers back to counts
// only where it is written out.
func (s *Symbol) Unnamed() []*Unnamed {
	var out []*Unnamed
	for _, p := range s.parts {
		if p.symbol != nil {
			out = append(out, p.symbol.Unnamed()...)
		} else {
			out = append(out, p.unnamed)
		}
	}
	return out
}

// Numbers returns the number a type gets instead of its own.
type Numbers func(*Unnamed) int

// Scope writes out what the type is in: a function, a class, a variable, or ""
// for a whole file.
func (u *Unnamed) Scope(n Numbers) string { return u.scope.string(n) }

// Class is what compilers count apart: the kind, and a lambda's parameters.
func (u *Unnamed) Class(n Numbers) string { return u.Kind + u.params.string(n) }

// ID identifies the type in every symbol that mentions it.
func (u *Unnamed) ID(n Numbers) string {
	id := u.Scope(n)
	if u.Kind[0] == 'U' {
		id += u.Class(n)
	}
	return id + u.tail(n(u))
}

func (u *Unnamed) tail(n int) string {
	switch {
	case u.Kind == lambdaKind:
		return lambdaText(n)
	case u.Kind[0] != 'U':
		name := u.Kind + strconv.Itoa(n)
		return strconv.Itoa(len(name)) + name
	case n == 0:
		return "_"
	}
	return strconv.Itoa(n-1) + "_"
}

// Rename writes the symbol with other numbers.
func (s *Symbol) Rename(n Numbers) string {
	var b strings.Builder
	at := 0
	for _, p := range s.parts {
		b.WriteString(s.Text[at:p.from])
		if at = p.to; p.symbol != nil {
			name := p.symbol.Rename(n)
			fmt.Fprint(&b, len(name), name)
		} else {
			b.WriteString(p.unnamed.tail(n(p.unnamed)))
		}
	}
	return b.String() + s.Text[at:]
}

// Parse reads a symbol. One that isn't C++, or mentions no such type, has an
// empty list.
func Parse(symbol string) (s *Symbol, err error) {
	s = &Symbol{Text: symbol}
	if strings.Contains(symbol, "?") {
		return parseWindows(symbol)
	}
	at := strings.Index(symbol, "_Z")
	if at < 0 || !hint(symbol) {
		return s, nil
	}
	if strings.Trim(symbol[:at], "_") != "" && !strings.HasSuffix(symbol[:at], "@") {
		return s, nil // a C name, or startup code
	}
	p := &parser{s: symbol, i: at + 2, out: s}
	defer p.recover(&s, &err)
	p.encoding()
	if p.i < len(symbol) && !strings.ContainsRune(".@#$", rune(symbol[p.i])) {
		p.fail("unexpected text")
	}
	return s, nil
}

// recover is for defer. It turns a failure into an error.
func (p *parser) recover(s **Symbol, err *error) {
	if r := recover(); r != nil {
		bad, ok := r.(failure)
		if !ok {
			panic(r)
		}
		*s, *err = nil, fmt.Errorf("can't read the symbol %s: %s at %d", p.s, string(bad), p.i)
	}
}

// library are names of the C++ library and the compiler outside of namespace std.
var library = []string{"9__gnu_cxx", "10__cxxabiv1", "11__gnu_debug", "11__mbstate_t", "13__va_list_tag"}

// Library reports whether a function is from the C++ library, and made with
// nothing but the library's types and built-in ones.
func Library(symbol string) (is bool) {
	name := strings.TrimLeft(symbol, "_")
	if name == symbol || !strings.HasPrefix(name, "Z") {
		return false
	}
	p := &parser{s: name, i: 1, out: &Symbol{}}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(failure); !ok {
				panic(r)
			}
			is = false
		}
	}()
	p.encoding()
	return !p.own && p.i == len(name)
}

// hint reports whether a symbol may mention an unnamed type.
func hint(s string) bool {
	for i := 1; i < len(s); i++ {
		if c := s[i]; s[i-1] == 'U' && (c == 'l' || c == 't' || c == 'b') || c == '_' && (s[i-1] == '$' || s[i-1] == '.') {
			return true
		}
	}
	return false
}

var numbered = regexp.MustCompile(`^(\$_|\._anon_|\._)(\d+)$`)

// node is a part of a name without back references.
type node struct {
	text  string
	kids  []*node
	num   *Unnamed
	loose bool // Path leaves it out
	step  bool // and this is a part of its own there
}

func (n *node) write(b *strings.Builder, f Numbers) {
	if n == nil {
		return
	}
	b.WriteString(n.text)
	for _, k := range n.kids {
		k.write(b, f)
	}
	if n.num != nil {
		b.WriteString(n.num.tail(f(n.num)))
	}
	if b.Len() > 1<<20 {
		panic(failure("too long"))
	}
}

func (n *node) string(f Numbers) string {
	var b strings.Builder
	n.write(&b, f)
	return b.String()
}

func leaf(s string) *node       { return &node{text: s} }
func list(kids ...*node) *node  { return &node{kids: kids} }
func loose(kids ...*node) *node { return &node{kids: kids, loose: true} }

// named is a name in parts. Written out as a type, two parts or more are
// between N and E; as the start of a longer name they aren't.
type named struct {
	node    *node
	parts   int
	body    *Unnamed // the lambda whose operator() it is
	generic bool     // and that is a template
}

func (n named) whole() *node {
	if n.parts > 1 {
		return list(loose(leaf("N")), n.node, loose(leaf("E")))
	}
	return n.node
}

func (n named) add(k *node, parts int) named {
	return named{node: list(n.node, k), parts: n.parts + parts}
}

type failure string

type parser struct {
	s     string
	i     int
	subs  []named
	depth int
	bare  bool // template arguments belong to what is around the type
	own   bool // it mentions something that isn't from the C++ library
	out   *Symbol
}

func (p *parser) fail(why string) { panic(failure(why)) }

func (p *parser) at(k int) byte {
	if p.i+k < len(p.s) {
		return p.s[p.i+k]
	}
	return 0
}

func (p *parser) take(n int) *node {
	if p.i+n > len(p.s) {
		p.fail("it ends too early")
	}
	p.i += n
	return leaf(p.s[p.i-n : p.i])
}

func (p *parser) is(s string) bool { return strings.HasPrefix(p.s[p.i:], s) }

func (p *parser) eat(s string) bool {
	if p.is(s) {
		p.i += len(s)
		return true
	}
	return false
}

func (p *parser) need(s string) *node {
	if !p.eat(s) {
		p.fail("no " + s)
	}
	return leaf(s)
}

func (p *parser) push(n named) named {
	p.subs = append(p.subs, n)
	return n
}

func (p *parser) enter() func() {
	if p.depth++; p.depth > 1000 {
		p.fail("too deep")
	}
	return func() { p.depth-- }
}

func digit(c byte) bool { return c >= '0' && c <= '9' }
func lower(c byte) bool { return c >= 'a' && c <= 'z' }

func (p *parser) while(ok func(byte) bool) *node {
	from := p.i
	for ok(p.at(0)) {
		p.i++
	}
	return leaf(p.s[from:p.i])
}

func (p *parser) digits() *node { return p.while(digit) }

// many reads parts up to the end mark.
func (p *parser) many(end string, one func() *node) *node {
	l := list()
	for !p.eat(end) {
		l.kids = append(l.kids, one())
	}
	l.kids = append(l.kids, leaf(end))
	return l
}

func (p *parser) encoding() *node {
	defer p.enter()()
	switch p.at(0) {
	case 'T':
		switch c := p.at(1); c {
		case 'V', 'T', 'I', 'S':
			return list(p.take(2), p.typ())
		case 'A':
			return list(p.take(2), p.arg())
		case 'W', 'H':
			return list(p.take(2), p.name().whole())
		case 'C':
			return list(p.take(2), p.typ(), p.digits(), p.need("_"), p.typ())
		case 'h', 'v':
			return list(p.take(1), p.offset(), p.encoding())
		case 'c':
			return list(p.take(2), p.offset(), p.offset(), p.encoding())
		}
		p.fail("unknown special name")
	case 'G':
		switch p.at(1) {
		case 'V':
			return list(p.take(2), p.name().whole())
		case 'R':
			return list(p.take(2), p.name().whole(), p.while(func(c byte) bool { return digit(c) || c >= 'A' && c <= 'Z' || c == '_' }))
		case 'T':
			return list(p.take(3), p.encoding())
		}
		p.fail("unknown special name")
	}
	top := p.depth == 1
	n := p.name()
	if top {
		p.out.Body, p.out.Generic = n.body, n.generic
	}
	return list(n.whole(), loose(p.params("E.@#"), p.constraint()))
}

func (p *parser) params(end string) *node {
	l := list()
	for p.i < len(p.s) && strings.IndexByte(end, p.at(0)) < 0 && !p.is("QE") && p.at(0) != 'Q' {
		l.kids = append(l.kids, p.typ())
	}
	return l
}

func (p *parser) constraint() *node {
	if p.at(0) == 'Q' {
		was := p.own
		n := list(p.take(1), p.expr())
		p.own = was // concepts have no namespace there
		return n
	}
	return nil
}

func (p *parser) offset() *node {
	num := func() *node {
		n := list()
		if p.at(0) == 'n' {
			n.kids = append(n.kids, p.take(1))
		}
		n.kids = append(n.kids, p.digits(), p.need("_"))
		return n
	}
	if p.at(0) == 'v' {
		return list(p.take(1), num(), num())
	}
	return list(p.need("h"), num())
}

// name reads the name of a function, a variable or a type.
func (p *parser) name() named {
	defer p.enter()()
	switch {
	case p.at(0) == 'N':
		return p.nested(nil)
	case p.at(0) == 'Z':
		return p.local()
	case p.at(0) == 'S' && p.at(1) != 't':
		n := p.substitution()
		if p.at(0) == 'I' {
			n = n.add(p.args(), 0)
		}
		return n
	}
	return p.unscoped(nil)
}

func (p *parser) unscoped(scope *node) named {
	n := named{node: scope}
	n, _ = p.unqualified(n)
	template := -1
	if p.at(0) == 'I' {
		template = len(p.subs)
		p.push(n)
		n = n.add(p.args(), 0)
	}
	if p.is("MUl") { // Apple's clang writes no N and E around a lambda of an inline variable
		if template >= 0 && template < len(p.subs) {
			p.subs = slices.Delete(p.subs, template, template+1)
		}
		n, _ = p.unqualified(n.add(p.take(1), 0))
	}
	return n
}

func (p *parser) nested(scope *node) named {
	p.need("N")
	quals := p.while(func(c byte) bool { return strings.IndexByte("rVKROH", c) >= 0 })
	cur := named{node: scope}
	pushed := false
	var last, body *Unnamed
	generic := false
	for !p.eat("E") {
		c, d := p.at(0), p.at(1)
		if c == 'S' && d != 't' {
			cur, pushed = p.substitution(), false
			continue
		}
		if c == 'M' {
			cur = cur.add(p.take(1), 0)
			continue
		}
		closure := last
		last = nil
		switch {
		case c == 'I':
			cur, generic = cur.add(p.args(), 0), body != nil
		case c == 'T':
			cur, body = cur.add(p.templateParam(), 1), nil
		case c == 'D' && (d == 't' || d == 'T'):
			cur, body = cur.add(p.decltype(), 1), nil
		default:
			body = nil
			if p.is("cl") {
				body = closure
			}
			cur, last = p.unqualified(cur)
		}
		p.push(cur)
		pushed = true
	}
	if pushed {
		p.subs = p.subs[:len(p.subs)-1]
	}
	if quals.text != "" {
		cur = named{node: list(loose(leaf("N"), quals), cur.node, loose(leaf("E")))}
	}
	cur.body, cur.generic = body, body != nil && generic
	return cur
}

func (p *parser) local() named {
	first, from := p.depth == 2, p.i+1
	scope := list(p.need("Z"), p.encoding(), p.need("E"))
	if first {
		p.out.In = p.s[:from-1] + p.s[from:p.i-1]
	}
	switch {
	case p.at(0) == 's':
		return named{node: list(scope, p.take(1), p.discriminator())}
	case p.at(0) == 'd':
		scope.kids = append(scope.kids, p.take(1), p.digits(), p.need("_"))
	}
	if p.at(0) == 'N' {
		return p.nested(scope)
	}
	n := p.unscoped(scope)
	return n.add(p.discriminator(), 0)
}

func (p *parser) discriminator() *node {
	switch {
	case p.at(0) == '_' && digit(p.at(1)):
		return p.take(2)
	case p.is("__") && digit(p.at(2)):
		return list(p.take(2), p.digits(), p.need("_"))
	}
	return nil
}

func (p *parser) substitution() named {
	p.need("S")
	c := p.at(0)
	if lower(c) {
		if strings.IndexByte("absiod", c) < 0 {
			p.fail("unknown abbreviation")
		}
		n := named{node: leaf("S" + p.take(1).text), parts: 1}
		if p.at(0) == 'B' {
			return p.push(n.add(p.tags(), 0))
		}
		return n
	}
	k := 0
	if id := p.while(func(c byte) bool { return digit(c) || c >= 'A' && c <= 'Z' }); id.text != "" {
		v, err := strconv.ParseUint(id.text, 36, 31)
		if err != nil {
			p.fail("a bad back reference")
		}
		k = int(v) + 1
	}
	p.need("_")
	if k >= len(p.subs) {
		p.fail("a back reference to nothing")
	}
	return p.subs[k]
}

func (p *parser) tags() *node {
	l := list()
	for p.at(0) == 'B' {
		l.kids = append(l.kids, p.take(1), p.source())
	}
	return l
}

func (p *parser) source() *node {
	from := p.i
	n, err := strconv.Atoi(p.digits().text)
	if err != nil || n == 0 {
		p.fail("no name")
	}
	p.take(n)
	return leaf(p.s[from:p.i])
}

// unqualified reads the next part of a name. If it's an unnamed type, that is
// returned too.
func (p *parser) unqualified(n named) (named, *Unnamed) {
	if p.eat("St") {
		n = n.add(leaf("St"), 0)
	} else if n.node == nil && !slices.ContainsFunc(library, p.is) {
		p.own = true
	}
	for p.at(0) == 'L' || p.at(0) == 'F' {
		n = n.add(loose(p.take(1)), 0)
	}
	var k *node
	var u *Unnamed
	from := p.i // of what tail returns
	switch c, d := p.at(0), p.at(1); {
	case digit(c):
		k = p.source()
		name := strings.TrimLeft(k.text, "0123456789")
		if m := numbered.FindStringSubmatch(name); m != nil {
			v, _ := strconv.Atoi(m[2])
			u = &Unnamed{Kind: m[1], Number: v, scope: n.node}
		} else if strings.HasPrefix(name, "_Z") {
			q := &parser{s: name, i: 2, out: &Symbol{Text: name}, depth: p.depth}
			k = list(leaf("_Z"), q.encoding(), leaf(name[q.i:]))
			p.out.parts = append(p.out.parts, part{from, p.i, nil, q.out})
		}
	case c == 'U' && (d == 'l' || d == 't' || d == 'b'):
		u = &Unnamed{Kind: p.take(2).text, scope: n.node}
		if d == 'l' {
			u.params = list()
			for p.at(0) == 'T' && strings.IndexByte("yntpk", p.at(1)) >= 0 {
				u.params.kids = append(u.params.kids, p.templateDecl())
			}
			u.params.kids = append(u.params.kids, p.params("E"), p.constraint(), p.need("E"))
		}
		from = p.i
		if num := p.digits().text; num != "" {
			v, err := strconv.Atoi(num)
			if err != nil {
				p.fail("a bad number")
			}
			u.Number = v + 1
		}
		p.need("_")
	case c == 'C' && (digit(d) || d == 'I'):
		k = list(p.take(2))
		if d == 'I' {
			k.kids = append(k.kids, p.take(1), p.typ())
		}
	case c == 'D' && digit(d):
		k = p.take(2)
	case c == 'D' && d == 'C':
		k = list(p.take(2), p.many("E", p.source))
	case lower(c):
		k = p.operator()
	default:
		p.fail("no name")
	}
	if u != nil {
		p.out.parts = append(p.out.parts, part{from, p.i, u, nil})
		k = &node{num: u}
		if u.Kind[0] == 'U' {
			k.text, k.kids = u.Kind, []*node{u.params}
		}
	}
	return n.add(&node{kids: []*node{k, loose(p.tags())}, step: true}, 1), u
}

func (p *parser) operator() *node {
	switch op := p.take(2); {
	case op.text == "li":
		return list(op, p.source())
	case op.text == "cv":
		was := p.bare
		p.bare = true
		t := p.typ()
		p.bare = was
		return list(op, t)
	case op.text[0] == 'v' && digit(op.text[1]):
		p.i--
		return list(leaf("v"), p.source())
	default:
		return op
	}
}

func (p *parser) templateParam() *node {
	l := list(p.need("T"))
	if p.at(0) == 'L' {
		l.kids = append(l.kids, p.take(1), p.digits(), p.need("_"))
	}
	l.kids = append(l.kids, p.digits(), p.need("_"))
	return l
}

func (p *parser) templateDecl() *node {
	switch p.at(1) {
	case 'y':
		return p.take(2)
	case 'n':
		return list(p.take(2), p.typ())
	case 'p':
		return list(p.take(2), p.templateDecl())
	case 'k':
		return list(p.take(2), p.name().whole())
	case 't':
		return list(p.take(2), p.many("E", p.templateDecl))
	}
	p.fail("unknown template parameter")
	return nil
}

func (p *parser) args() *node {
	was := p.bare
	p.bare = false
	defer func() { p.bare = was }()
	return list(p.need("I"), p.many("E", p.arg))
}

func (p *parser) arg() *node {
	switch p.at(0) {
	case 'X':
		return list(p.take(1), p.expr(), p.need("E"))
	case 'J':
		return list(p.take(1), p.many("E", p.arg))
	case 'L':
		return p.literal()
	case 'Q':
		return p.constraint()
	case 'T':
		if strings.IndexByte("yntpk", p.at(1)) >= 0 {
			return list(p.templateDecl(), p.arg())
		}
	}
	return p.typ()
}

func (p *parser) literal() *node {
	p.need("L")
	if p.eat("_Z") || p.eat("Z") {
		return list(leaf("L_Z"), p.encoding(), p.need("E"))
	}
	return list(leaf("L"), p.typ(), p.while(func(c byte) bool { return digit(c) || lower(c) || c == '_' }), p.need("E"))
}

func (p *parser) decltype() *node {
	return list(p.take(2), p.expr(), p.need("E"))
}

func (p *parser) typ() *node {
	defer p.enter()()
	c, d := p.at(0), p.at(1)
	switch {
	case c == 'S' && d != 't':
		n := p.substitution()
		if p.at(0) != 'I' || p.bare {
			return n.whole()
		}
		return p.push(n.add(p.args(), 0)).whole()
	case c == 'T' && strings.IndexByte("sue", d) < 0:
		n := p.push(named{node: p.templateParam(), parts: 1})
		if p.at(0) == 'I' && !p.bare {
			n = p.push(n.add(p.args(), 0))
		}
		return n.whole()
	case c == 'T':
		return list(p.take(2), p.push(p.name()).whole())
	case c == 'D' && strings.IndexByte("defhisuacn", d) >= 0 && d != 0:
		return p.take(2)
	case c == 'D' && d == 'F':
		return list(p.take(2), p.while(func(c byte) bool { return digit(c) || c == 'b' || c == 'x' }), p.eatAny("_"))
	case c == 'D' && (d == 'B' || d == 'U'):
		if digit(p.at(2)) {
			return list(p.take(2), p.digits(), p.need("_"))
		}
		return list(p.take(2), p.expr(), p.need("_"))
	case c == 'D' && (d == 'k' || d == 'K'):
		return list(p.take(2), p.name().whole())
	case lower(c) && c != 'r' && c != 'u':
		return p.take(1)
	case digit(c) || c == 'N' || c == 'Z' || c == 'S' || c == 'U' && (d == 'l' || d == 't' || d == 'b'):
		return p.push(p.name()).whole()
	}
	return p.push(named{node: p.compound()}).node
}

func (p *parser) eatAny(s string) *node {
	if p.eat(s) {
		return leaf(s)
	}
	return nil
}

// compound reads a type that is made of others.
func (p *parser) compound() *node {
	c, d := p.at(0), p.at(1)
	switch {
	case c == 'r' || c == 'V' || c == 'K':
		quals := p.while(func(c byte) bool { return c == 'r' || c == 'V' || c == 'K' })
		if p.function() {
			return list(quals, p.compound())
		}
		return list(quals, p.typ())
	case c == 'P' || c == 'R' || c == 'O' || c == 'C' || c == 'G':
		return list(p.take(1), p.typ())
	case c == 'U':
		l := list(p.take(1), p.source())
		if p.at(0) == 'I' {
			l.kids = append(l.kids, p.args())
		}
		return list(l, p.typ())
	case c == 'u':
		l := list(p.take(1), p.source())
		if p.at(0) == 'I' {
			l.kids = append(l.kids, p.args())
		}
		return l
	case c == 'M':
		return list(p.take(1), p.typ(), p.typ())
	case c == 'A':
		p.take(1)
		if p.at(0) == '_' || digit(p.at(0)) {
			return list(leaf("A"), p.digits(), p.need("_"), p.typ())
		}
		return list(leaf("A"), p.expr(), p.need("_"), p.typ())
	case c == 'D' && d == 'v':
		p.take(2)
		if p.eat("_") {
			return list(leaf("Dv_"), p.expr(), p.need("_"), p.typ())
		}
		return list(leaf("Dv"), p.digits(), p.need("_"), p.typ())
	case c == 'D' && d == 'p':
		return list(p.take(2), p.typ())
	case c == 'D' && (d == 't' || d == 'T'):
		return p.decltype()
	case p.function():
		l := list()
		switch {
		case p.is("Do"):
			l = list(p.take(2))
		case p.is("DO"):
			l = list(p.take(2), p.expr(), p.need("E"))
		case p.is("Dw"):
			l = list(p.take(2), p.many("E", p.typ))
		}
		l.kids = append(l.kids, p.eatAny("Dx"), p.need("F"), p.eatAny("Y"))
		return list(l, p.many("E", func() *node {
			if (p.at(0) == 'R' || p.at(0) == 'O') && p.at(1) == 'E' {
				return p.take(1)
			}
			return p.typ()
		}))
	}
	p.fail("no type")
	return nil
}

// function reports whether a function type follows.
func (p *parser) function() bool {
	return p.at(0) == 'F' || p.at(0) == 'D' && strings.IndexByte("oOwx", p.at(1)) >= 0
}
