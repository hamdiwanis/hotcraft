package session

import "slices"

// union has the files of all units, each once. With many units that share many
// headers it takes long to make, so it is kept until a unit has other files.
type union struct {
	units []*unit
	deps  [][]string
	files []string
}

func (n *union) of(units []*unit) []string {
	same := slices.Equal(n.units, units)
	for i := 0; same && i < len(units); i++ {
		was, now := n.deps[i], units[i].deps
		same = len(was) == len(now) && (len(now) == 0 || &was[0] == &now[0])
	}
	if same {
		return n.files
	}
	n.units, n.deps, n.files = slices.Clone(units), nil, nil
	seen := map[string]bool{}
	for _, u := range units {
		n.deps = append(n.deps, u.deps)
		for _, f := range u.files() {
			if !seen[f] {
				seen[f] = true
				n.files = append(n.files, f)
			}
		}
	}
	return n.files
}
