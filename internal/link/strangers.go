package link

import (
	"slices"
	"sort"
	"strings"
)

// Stranger finds what refers to one of these addresses, though it's in no
// source: where that is, or 0. code is what the program or library was built
// with, and data what it has in memory now. size is that of what is at the first one.
func (p *Program) Stranger(code, data []Stretch, slide, size uint64, to ...uint64) uint64 {
	ours, targets := slices.Clone(p.ours), targetsX86
	for i := range ours {
		ours[i].from, ours[i].to = ours[i].from+slide, ours[i].to+slide
	}
	ours.sorted()
	if p.JumpSize == 4 {
		targets = targetsARM64
	}
	for n := 0; n < len(to); n++ {
		size := size
		if n > 0 {
			size = 1
		}
		for _, s := range data {
			for i := int(-s.Addr & 7); i+8 <= len(s.Bytes); i += 8 {
				if at := s.Addr + uint64(i); le.Uint64(s.Bytes[i:])-to[n] >= size || ours.at(at) != nil {
					continue
				} else if !slots(s.Name) {
					return at
				} else if !slices.Contains(to, at) {
					to = append(to, at) // it matters if someone uses it
				}
			}
		}
		for _, s := range code {
			has := func(from, end int) (yes bool) {
				targets(s.Bytes[from:end], s.Addr+uint64(from), func(v uint64) { yes = yes || v-to[n] < size })
				return yes
			}
			if stubs := strings.HasPrefix(s.Name, ".plt") || strings.HasPrefix(s.Name, "__stubs") || s.Name == "__auth_stubs"; stubs {
				const most = 12 // from a stub's start to the end of the instruction that has the address
				for i := 0; i < len(s.Bytes); i += 4 {
					if at := s.Addr + uint64(i); has(i, min(i+most, len(s.Bytes))) && !slices.Contains(to, at) {
						to = append(to, at)
					}
				}
				continue
			}
			var who uint64
			ours.others(s, func(from, end int) {
				if who == 0 && has(from, end) {
					n := sort.Search(end-from, func(n int) bool { return has(from, from+n) })
					who = s.Addr + uint64(from+n) - 1
				}
			})
			if who != 0 {
				return who
			}
		}
	}
	return 0
}

// slots reports whether a part has the addresses that code gets at by name.
func slots(part string) bool {
	return strings.HasPrefix(strings.TrimLeft(part, "._"), "got") || part == "__auth_got" || part == "__la_symbol_ptr"
}

// others calls f with the pieces of a part that aren't in the ranges.
func (r ranges) others(s Stretch, f func(from, end int)) {
	for i := 0; i < len(s.Bytes); {
		if o := r.at(s.Addr + uint64(i)); o != nil {
			i = int(o.to - s.Addr)
			continue
		}
		end := i
		for end < len(s.Bytes) && r.at(s.Addr+uint64(end)) == nil {
			end++
		}
		f(i, end)
		i = end
	}
}
