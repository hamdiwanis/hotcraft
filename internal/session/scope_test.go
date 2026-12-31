package session

import (
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/link"
)

func TestNearLibraries(t *testing.T) {
	for _, e := range []struct {
		name  string
		order string // of loading
		needs map[string]string
		want  link.Bond // of a and b
		under bool      // b needs a
	}{
		{name: "strangers", order: "ab", want: link.Two},
		{name: "loaded with b", order: "ba", needs: map[string]string{"b": "a"}, want: link.One, under: true},
		{name: "loaded before b", order: "ab", needs: map[string]string{"b": "a"}, want: link.Two, under: true},
		{name: "through another", order: "bca", needs: map[string]string{"b": "c", "c": "a"}, want: link.One, under: true},
		{name: "both with another", order: "cab", needs: map[string]string{"c": "ab"}, want: link.One},
		{name: "one with another", order: "acb", needs: map[string]string{"c": "ab"}, want: link.Doubtful},
		{name: "each for itself", order: "acbd", needs: map[string]string{"c": "a", "d": "b"}, want: link.Two},
		{name: "in a circle", order: "ab", needs: map[string]string{"a": "b", "b": "a"}, want: link.One, under: true},
	} {
		g := loads{says: func(l agent.Loaded) linked {
			v := linked{own: "lib" + strings.TrimPrefix(l.Path, "/plug/") + ".1"}
			for _, n := range e.needs[strings.TrimPrefix(l.Path, "/plug/")] {
				v.needs = append(v.needs, "lib"+string(n)+".1")
			}
			return v
		}}
		id := map[string]uint64{}
		for i, n := range e.order {
			id[string(n)] = uint64(i + 1)
			g.all = append(g.all, agent.Loaded{Image: agent.Image{ID: uint64(i + 1)}, Path: "/plug/" + string(n)})
		}
		if got := g.near(id["a"], id["b"]); got != e.want {
			t.Errorf("%s: %v, want %v", e.name, got, e.want)
		}
		if got := g.near(id["b"], id["a"]); got != e.want {
			t.Errorf("%s, the other way round: %v, want %v", e.name, got, e.want)
		}
		if got := g.under(id["a"], id["b"]); got != e.under {
			t.Errorf("%s: b needs a: %v, want %v", e.name, got, e.under)
		}
	}
}
