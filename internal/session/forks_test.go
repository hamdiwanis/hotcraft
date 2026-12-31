package session

import (
	"slices"
	"testing"
)

func TestLasting(t *testing.T) {
	for _, c := range []struct {
		looks [][]int
		want  []int
		n     int
	}{
		{[][]int{{}}, nil, 1},
		{[][]int{{1, 2}, {}}, nil, 2},
		{[][]int{{1}, {2}}, nil, 2},
		{[][]int{{1, 2}, {2, 3}, {2, 4}, {2}, {5, 2}}, []int{2}, 5},
	} {
		n := 0
		got := lasting(func() []int { n++; return slices.Clone(c.looks[n-1]) })
		if !slices.Equal(got, c.want) || n != c.n {
			t.Errorf("%v: %v after %d looks", c.looks, got, n)
		}
	}
}
