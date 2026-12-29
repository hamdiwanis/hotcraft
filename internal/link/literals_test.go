package link

import (
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Rows are written as "name value value|literal": a name in capitals isn't a text.
func TestSameRows(t *testing.T) {
	read := func(list string) (out [][]obj.Cell) {
		for _, row := range strings.Split(list, "; ") {
			var cells []obj.Cell
			members, literal, memory := strings.Cut(row, "|")
			for i, m := range strings.Fields(members) {
				cells = append(cells, obj.Cell{Off: int64(i), Content: m, Text: m >= "a" && m <= "zz"})
			}
			if memory {
				cells = append(cells, obj.Cell{Off: 9, Content: literal, Memory: true})
			}
			out = append(out, cells)
		}
		return out
	}
	for _, c := range []struct {
		name, was, is string
		same          bool
	}{
		{"nothing", "a 1|0; b 2|0", "a 1|0; b 2|0", true},
		{"a value", "a 1|0; b 2|0", "a 1|0; b 3|0", true},
		{"a value that another row has", "a 1|0; b 2|0", "a 2|0; b 2|0", true},
		{"both values", "a 1|0; b 2|0", "a 3|0; b 4|0", true},
		{"values of a literal", "a 1|0; b 2|0", "a 1|5; b 2|0", true},
		{"a row at the end", "a 1|0; b 2|0", "a 1|0; b 2|0; c 3|0", true},
		{"a row at the end, and a value", "a 1|0; b 2|0", "a 3|0; b 2|0; c 1|0", true},
		{"the last row is gone", "a 1|0; b 2|0", "a 1|0", true},
		{"swapped", "a 1|0; b 2|0", "b 2|0; a 1|0", false},
		{"swapped, with other values", "a 1|0; b 2|0", "b 3|0; a 4|0", false},
		{"names or values swapped", "a 1|0; b 2|0", "b 1|0; a 2|0", false},
		{"a row at the start", "a 1|0; b 2|0", "c 3|0; a 1|0; b 2|0", false},
		{"the first row is gone", "a 1|0; b 2|0", "b 2|0", false},
		{"a row in the middle is gone", "a 1|0; b 2|0; c 3|0", "a 1|0; c 3|0", false},
		{"another row instead", "a 1 7|0; b 2 7|0", "a 1 7|0; c 3 7|0", false},
		{"another name", "a 1 7|0; b 2 7|0", "c 1 7|0; b 2 7|0", true},
		{"another name, and a value", "a 1 7|0; b 2 7|0", "c 1 8|0; b 2 7|0", false},
		{"another name, and nothing of its own", "a 7|0; b 7|0", "c 7|0; b 7|0", false},
		{"another name without numbers", "a|0; b|0", "c|0; b|0", false},
		{"two other names", "a 1|0; b 2|0", "c 1|0; d 2|0", false},
		{"another name, and one more", "a 1|0; b 2|0", "c 1|0; b 2|0; d 3|0", false},
		{"the first gone and one at the end", "a 1|1; b 3|3", "b 3|3; c 5|5", false},
		{"numbers: a value", "1 7 7|0; 2 8 8|0", "1 7 9|0; 2 8 8|0", true},
		{"numbers: another row", "1 7 7|0; 2 8 8|0", "1 7 7|0; 3 9 8|0", false},
		{"only literals: a value", "|1; |2", "|1; |3", true},
		{"only literals: swapped", "|1; |2", "|2; |1", false},
		{"only literals: one at the end", "|0; |0", "|0; |0; |0", true},
		{"no literals", "a 1; b 2", "b 2; a 1", true},
	} {
		if got := sameRows(read(c.was), read(c.is)); got != c.same {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
