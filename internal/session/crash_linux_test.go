package session

import (
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// The C library doesn't tell the names of its hidden functions.
func TestHiddenCrash(t *testing.T) {
	for called, want := range map[string]string{
		"free":        "free crashed, so the heap is damaged",
		"__libc_free": "free crashed, so the heap is damaged",
		"_ZdlPvm":     "operator delete(void*, unsigned long) crashed, so the heap is damaged",
		"fclose":      "it was in fclose, which may hold a lock",
	} {
		caller := &function{name: "title", from: 0x1000, to: 0x1100, patched: true,
			atom: &obj.Atom{Relocs: []obj.Reloc{{Off: 0x10, Sym: &obj.Sym{Name: called}}}}}
		c := &Crash{raw: &agent.Crash{Inner: 128}, calls: []call{
			{agent.Frame{Name: "abort", Exact: true}, nil},
			{agent.Frame{Name: "?"}, nil},
			{agent.Frame{PC: 0x1014}, caller},
		}}
		if n, err := new(Session).abandon(c, nil); n != 2 || err == nil || err.Error() != want {
			t.Errorf("%s: %d, %v", called, n, err)
		}
	}
}
