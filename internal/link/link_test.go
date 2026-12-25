package link

import (
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestClone(t *testing.T) {
	was := &obj.File{}
	p := &Program{
		Globals: map[string]*Known{"f": {Addr: 1, FP: "old"}},
		Locals:  map[string]map[string]*Known{"a.c": {"g": {Addr: 2}}},
		Objects: map[string]*obj.File{"a.c": was},
		Spare:   map[string]*obj.File{"c.c": was},

		Optimised: map[string]bool{"a.c": true},
	}
	p.Baseline("a.c", was)
	p.point("a.c", map[string]bool{"f": true})
	c := p.Clone()
	c.Globals["f"].FP = "new"
	c.Globals["added"] = &Known{}
	c.Locals["a.c"]["g"].Addr = 3
	c.Locals["b.c"] = nil
	c.Objects["a.c"] = &obj.File{}
	delete(c.Spare, "c.c")
	c.Optimised["a.c"] = false
	c.names["added"] = true
	c.point("a.c", map[string]bool{"added": true})
	c.old = append(c.old, retired{})
	if p.Globals["f"].FP != "old" || len(p.Globals) != 1 || p.Locals["a.c"]["g"].Addr != 2 || len(p.Locals) != 1 || p.Objects["a.c"] != was || len(p.Spare) != 1 ||
		!p.Optimised["a.c"] || len(p.names) != 0 || len(p.taken["a.c"]) != 1 || len(p.old) != 0 {
		t.Errorf("a change to the copy reached the original: %+v", p)
	}
}
