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
	}
	c := p.Clone()
	c.Globals["f"].FP = "new"
	c.Globals["added"] = &Known{}
	c.Locals["a.c"]["g"].Addr = 3
	c.Locals["b.c"] = nil
	c.Objects["a.c"] = &obj.File{}
	if p.Globals["f"].FP != "old" || len(p.Globals) != 1 || p.Locals["a.c"]["g"].Addr != 2 || len(p.Locals) != 1 || p.Objects["a.c"] != was {
		t.Errorf("a change to the copy reached the original: %+v", p)
	}
}
