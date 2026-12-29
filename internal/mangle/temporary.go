package mangle

import "strings"

// Temporary returns the variable that keeps a temporary object alive, from the
// object's symbol: _ZL4devs for _ZGRL4devs0_, the second one that devs has. One
// outside of namespaces has the name that it has in the source.
func Temporary(symbol string) (variable string, ok bool) {
	name := strings.TrimLeft(symbol, "_")
	under := symbol[:len(symbol)-len(name)]
	if under == "" || !strings.HasPrefix(name, "ZGR") {
		return "", false
	}
	p := &parser{s: name, i: len("ZGR"), out: &Symbol{}}
	defer func() {
		if r := recover(); r != nil {
			if _, bad := r.(failure); !bad {
				panic(r)
			}
			variable, ok = under+"Z"+strings.TrimPrefix(name, "ZGR"), true
		}
	}()
	p.name()
	of := name[len("ZGR"):p.i]
	if digit(of[0]) {
		return under[1:] + strings.TrimLeft(of, "0123456789"), true
	}
	return under + "Z" + of, true
}
