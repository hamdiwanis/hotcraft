package mangle

import "strings"

// Path returns what a symbol names without what the parameters and the result
// of its functions are, and whether they are const or static. Each name in it
// comes after a "::". It is "" for one that isn't C++.
func Path(symbol string) (path string) {
	name := strings.TrimLeft(symbol, "_")
	if name == symbol || !strings.HasPrefix(name, "Z") {
		return ""
	}
	p := &parser{s: name, i: 1, out: &Symbol{}}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(failure); !ok {
				panic(r)
			}
			path = ""
		}
	}()
	var b strings.Builder
	p.encoding().path(&b)
	return strings.ReplaceAll(b.String(), "::"+nameless, "") + name[p.i:]
}

func (n *node) path(b *strings.Builder) {
	if n == nil || n.loose {
		return
	}
	if n.step {
		b.WriteString("::")
	}
	b.WriteString(n.text)
	for _, k := range n.kids {
		k.path(b)
	}
	if n.num != nil {
		b.WriteString(n.num.tail(n.num.Number))
	}
	if b.Len() > 1<<20 {
		panic(failure("too long"))
	}
}
