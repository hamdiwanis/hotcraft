package session

import (
	"fmt"
	"slices"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

func TestFiles(t *testing.T) {
	s := &Session{unread: unread{files: []string{"asm.s", "a.h"}}}
	s.others = []string{"other.c"}
	for i := range 3 {
		s.units = append(s.units, &unit{Entry: compdb.Entry{Source: fmt.Sprintf("%d.c", i)}, deps: []string{"a.h", "b.h"}})
	}
	want := func(files ...string) {
		t.Helper()
		for range 2 {
			if got := s.Files(); !slices.Equal(got, files) {
				t.Errorf("%v, not %v", got, files)
			}
		}
	}
	want("0.c", "a.h", "b.h", "1.c", "2.c", "asm.s")
	s.units[1].deps = []string{"a.h", "c.h"}
	want("0.c", "a.h", "b.h", "1.c", "c.h", "2.c", "asm.s")
	s.units[1].deps = nil
	want("0.c", "a.h", "b.h", "1.c", "2.c", "asm.s")
	s.units[0] = &unit{Entry: compdb.Entry{Source: "new.c"}, deps: s.units[0].deps}
	want("new.c", "a.h", "b.h", "1.c", "2.c", "asm.s")
	s.units = s.units[:2]
	want("new.c", "a.h", "b.h", "1.c", "asm.s")
}

// TestManyFiles has units with the same headers. Asking again must not go
// through all of them.
func TestManyFiles(t *testing.T) {
	s := &Session{}
	var headers []string
	for i := range 500 {
		headers = append(headers, fmt.Sprintf("%d.h", i))
	}
	for i := range 1000 {
		s.units = append(s.units, &unit{Entry: compdb.Entry{Source: fmt.Sprintf("%d.c", i)}, deps: slices.Clone(headers)})
	}
	s.Files()
	first := s.all.files
	if s.Files(); &first[0] != &s.all.files[0] {
		t.Error("the list was made again")
	}
}
