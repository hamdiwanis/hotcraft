package decl

import (
	"slices"
	"testing"
)

func TestInside(t *testing.T) {
	const source = `int f(int k)
{
	static int n = 1;
	if (k) { static long m, n; }
	int other = n; { static
		char n; }
	n++;
}
int g() { static int n; return n; } int h() { static int n; return n; }
int last() { return 1; }`
	s := Scan(source)
	for line, want := range map[int][]int{1: {3, 4, 6}, 2: {3, 4, 6}, 9: nil, 10: nil, 11: nil} {
		if got := s.Inside(Static, "n", line); !slices.Equal(got, want) {
			t.Errorf("line %d: %v, want %v", line, got, want)
		}
	}
}
