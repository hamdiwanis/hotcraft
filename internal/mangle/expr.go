package mangle

import "strings"

// How many expressions follow an operator. Others are read by expr itself.
var operands = map[string]int{
	"aa": 2, "an": 2, "aN": 2, "aS": 2, "cm": 2, "ds": 2, "dv": 2, "dV": 2, "eo": 2, "eO": 2, "eq": 2, "ge": 2, "gt": 2,
	"ix": 2, "le": 2, "ls": 2, "lS": 2, "lt": 2, "mi": 2, "mI": 2, "ml": 2, "mL": 2, "ne": 2, "oo": 2, "or": 2, "oR": 2,
	"pl": 2, "pL": 2, "pm": 2, "rm": 2, "rM": 2, "rs": 2, "rS": 2, "ss": 2, "dt": 2, "pt": 2,
	"ad": 1, "aw": 1, "co": 1, "da": 1, "de": 1, "dl": 1, "ng": 1, "nt": 1, "nx": 1, "ps": 1, "sz": 1, "az": 1, "tw": 1, "te": 1, "sp": 1, "sZ": 1,
	"tr": 0, "qu": 3,
}

// expr reads an expression, which template arguments and return types can have.
func (p *parser) expr() *node {
	defer p.enter()()
	if p.at(0) == 'L' {
		return p.literal()
	}
	if p.at(0) == 'T' {
		return p.templateParam()
	}
	if digit(p.at(0)) {
		return p.simple()
	}
	if p.at(0) == 'f' {
		if d := p.at(1); d == 'p' || d == 'L' && digit(p.at(2)) {
			return p.param()
		}
		l := list(p.take(4), p.expr())
		if t := l.kids[0].text; t[1] == 'L' || t[1] == 'R' {
			l.kids = append(l.kids, p.expr())
		}
		return l
	}
	if p.at(0) == 'u' {
		return list(p.take(1), p.source(), p.many("E", p.arg))
	}
	op := p.take(2)
	l := list(op)
	add := func(n ...*node) *node { l.kids = append(l.kids, n...); return l }
	if n, ok := operands[op.text]; ok {
		if (op.text == "pp" || op.text == "mm") && p.at(0) == '_' {
			add(p.take(1))
		}
		for range n {
			add(p.expr())
		}
		return l
	}
	switch op.text {
	case "pp", "mm":
		return add(p.eatAny("_"), p.expr())
	case "gs":
		return add(p.expr())
	case "cl", "cp", "il", "sP":
		if op.text == "sP" {
			return add(p.many("E", p.arg))
		}
		return add(p.many("E", p.expr))
	case "tl":
		return add(p.typ(), p.many("E", p.expr))
	case "cv":
		was := p.bare
		p.bare = true
		add(p.typ())
		p.bare = was
		if p.eat("_") {
			return add(leaf("_"), p.many("E", p.expr))
		}
		return add(p.expr())
	case "dc", "sc", "cc", "rc":
		return add(p.typ(), p.expr())
	case "st", "at", "ti":
		return add(p.typ())
	case "di":
		return add(p.source(), p.expr())
	case "dx":
		return add(p.expr(), p.expr())
	case "dX":
		return add(p.expr(), p.expr(), p.expr())
	case "nw", "na":
		add(p.many("_", p.expr), p.typ())
		if p.eat("pi") {
			return add(leaf("pi"), p.many("E", p.expr))
		}
		if p.is("il") {
			return add(p.expr())
		}
		return add(p.need("E"))
	case "rq":
		return add(p.many("E", p.requirement))
	case "rQ":
		return add(p.many("_", p.typ), p.many("E", p.requirement))
	case "sr":
		return add(p.unresolved())
	case "on", "dn":
		p.i -= 2
		return p.base()
	}
	p.fail("unknown expression " + op.text)
	return nil
}

func (p *parser) requirement() *node {
	switch p.at(0) {
	case 'X':
		l := list(p.take(1), p.expr(), p.eatAny("N"))
		if p.at(0) == 'R' {
			l.kids = append(l.kids, p.take(1), p.name().whole())
		}
		return l
	case 'T':
		return list(p.take(1), p.typ())
	case 'Q':
		return p.constraint()
	}
	p.fail("unknown requirement")
	return nil
}

func (p *parser) param() *node {
	if p.is("fpT") {
		return p.take(3)
	}
	l := list(p.take(2))
	if l.kids[0].text == "fL" {
		l.kids = append(l.kids, p.digits(), p.need("p"))
	}
	l.kids = append(l.kids, p.while(func(c byte) bool { return strings.IndexByte("rVK", c) >= 0 }), p.digits(), p.need("_"))
	return l
}

func (p *parser) simple() *node {
	n := p.source()
	p.own = true
	if p.at(0) == 'I' {
		return list(n, p.args())
	}
	return n
}

// unresolved reads a name that depends on a template's arguments, after sr.
func (p *parser) unresolved() *node {
	l := list()
	typ := func() {
		switch p.at(0) {
		case 'T':
			l.kids = append(l.kids, p.push(named{node: p.templateParam(), parts: 1}).node)
		case 'D':
			l.kids = append(l.kids, p.push(named{node: p.decltype(), parts: 1}).node)
		case 'S':
			if p.at(1) == 't' {
				l.kids = append(l.kids, p.push(p.unscoped(nil)).node)
				return
			}
			l.kids = append(l.kids, p.substitution().whole())
		default:
			l.kids = append(l.kids, p.typ())
			return
		}
		if p.at(0) == 'I' {
			l.kids = append(l.kids, p.args())
		}
	}
	switch {
	case p.at(0) == 'N':
		l.kids = append(l.kids, p.take(1))
		typ()
		l.kids = append(l.kids, p.many("E", p.simple))
	case digit(p.at(0)):
		l.kids = append(l.kids, p.many("E", p.simple))
	default:
		typ()
	}
	l.kids = append(l.kids, p.base())
	return l
}

func (p *parser) base() *node {
	switch {
	case p.is("dn"):
		if digit(p.at(2)) {
			return list(p.take(2), p.simple())
		}
		return list(p.take(2), p.typ())
	case p.eat("on"):
		l := list(leaf("on"), p.operator())
		if p.at(0) == 'I' {
			l.kids = append(l.kids, p.args())
		}
		return l
	}
	return p.simple()
}
