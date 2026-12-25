package link

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func custom(section string) bool {
	return section != "" && section != "asan_globals" && section != "COMMON" && section[0] != '.' && !strings.HasPrefix(section, "__")
}

// checkCollected finds changes in the sections that a program can walk
// through: linkers say where one starts and ends if its name is an identifier.
// Only they can put another entry there.
func (l *linker) checkCollected(source string, was, is *obj.File) {
	if !slices.Equal(collected(was), collected(is)) {
		l.reason("%s changes what the linker collects in a section", source)
	}
}

func collected(f *obj.File) []string {
	var out []string
	order := map[*obj.Atom]int{}
	for _, a := range f.Atoms {
		if custom(a.Section) {
			order[a] = len(order)
			out = append(out, fmt.Sprint(order[a], a.Section, a.Size))
		}
	}
	for _, s := range f.Defs {
		if i, ok := order[s.Atom]; ok {
			n := s.Name
			if !s.Global {
				n = strings.TrimRight(n, ".0123456789") // compilers number statics of functions
			}
			out = append(out, fmt.Sprint(i, n, s.Off))
		}
	}
	slices.Sort(out)
	return out
}
