package link

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// tools matches the sections that compilers fill, with -fprofile for example.
var tools = regexp.MustCompile(`^(COMMON|asan_globals|__(llvm|sancov)_.*|__patchable_function_entries|__mcount_loc)$`)

// custom reports whether the source names a section. All of Mach-O's own begin with __.
func custom(f *obj.File, section string) bool {
	return section != "" && section[0] != '.' && !tools.MatchString(section) && !(f.MachO && strings.HasPrefix(section, "__"))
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
		if custom(f, a.Section) {
			order[a] = len(order)
			out = append(out, fmt.Sprint(order[a], a.Section, a.Size))
			if a.Kind == obj.ROData { // hcc says that variables keep their value
				out = append(out, fmt.Sprint(order[a], f.Fingerprint(a)))
			}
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
