package session

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// What is patched and what stays must come from the same version of each file
// that both use. Otherwise one of them has another idea of a type or a function
// than the other.

// Held means that a save has to wait for another source, which has a mistake.
type Held struct {
	File, Source string
	By           error
}

func (h *Held) Error() string {
	return fmt.Sprintf("%s changed, and %s, which uses it, doesn't compile", filepath.Base(h.File), filepath.Base(h.Source))
}

func (h *Held) Unwrap() error { return h.By }

// madeFrom returns the versions of the files that these were compiled from.
func madeFrom(units []*unit, errs []error) map[string]version {
	out := map[string]version{}
	for i, u := range units {
		if errs[i] == nil {
			made := u.last.made
			if made == nil {
				made = versions(u.files())
			}
			maps.Copy(out, made)
		}
	}
	return out
}

// older returns those of the files that a unit's code in the program has another
// version of. What isn't known counts as compiled when the program was built.
// Code with a mistake can't be brought up to date when its library is loaded.
func (s *Session) older(u *unit, now map[string]version) (out []string) {
	v := s.view()
	for _, m := range s.modules() {
		if m.part(u) == nil && (m != s.exe || !u.lib || u.mistake == nil || s.part(u)) {
			continue
		}
		made := u.live().made
		if m.prog.Unsure[u.Source] != nil {
			made = nil
		}
		deps := u.files()
		if u.made == nil {
			deps = append(deps, v.named(deps, now)...)
		}
		for f, is := range now {
			was, ok := made[f]
			if ok && !v.same(f, was, is) || !ok && slices.Contains(deps, f) && !v.since(f, m.built.UnixNano(), is) {
				out = append(out, f)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// named adds those of the files that these include by their names. What doesn't
// compile doesn't say it.
func (v *view) named(from []string, files map[string]version) []string {
	out, by := slices.Clone(from), map[string][]string{}
	for f := range files {
		if !slices.Contains(from, f) {
			by[filepath.Base(f)] = append(by[filepath.Base(f)], f)
		}
	}
	for i := 0; i < len(out); i++ {
		for _, n := range v.text(out[i]).names {
			n = filepath.Base(n[1:])
			out = append(out, by[n]...)
			delete(by, n)
		}
	}
	return out
}

func (v *view) same(path string, a, b version) bool {
	if a == b {
		return true
	}
	x, ok := v.sum(path, a)
	y, too := v.sum(path, b)
	return ok && too && x == y
}

// since reports whether a file has had the text of a version since then.
func (v *view) since(path string, then int64, is version) bool {
	if was, known := texts.at(path, then); known {
		if now, ok := v.sum(path, is); ok {
			return now == was
		}
	}
	if is.changed <= then {
		return true
	}
	now, ok := v.sum(path, is)
	r := &v.s.recent
	r.mu.Lock()
	defer r.mu.Unlock()
	for was, sum := range r.sums[path] {
		if ok && was.changed <= then && sum == now {
			return true
		}
	}
	return false
}

// sum returns the hash of a version of a file, if it was ever read.
func (v *view) sum(path string, is version) ([sha256.Size]byte, bool) {
	if t := v.text(path); t.at[0] == is {
		return t.is, true
	}
	r := &v.s.recent
	r.mu.Lock()
	defer r.mu.Unlock()
	sum, ok := r.sums[path][is]
	return sum, ok
}

func (r *recent) note(path string, at version, sum [sha256.Size]byte) {
	if r.sums == nil {
		r.sums = map[string]map[version][sha256.Size]byte{}
	}
	if r.sums[path] == nil {
		r.sums[path] = map[version][sha256.Size]byte{}
	}
	r.sums[path][at] = sum
}

// beside returns the units that have to be compiled along with these: the
// program has older code of them, from a file that one of these uses too, or
// they may get a header now that hides another one. seen has those of before.
func (s *Session) beside(units []*unit, errs []error, seen map[*unit]bool) (out []*unit) {
	in, now := map[*unit]bool{}, madeFrom(units, errs)
	for _, u := range units {
		in[u] = true
	}
	came, by := s.came(units, errs), map[string][]string{}
	for _, u := range s.units {
		if missing(u.Source) {
			continue
		}
		hidden := len(came) > 0 && !seen[u] && s.view().hidden(u, came, by)
		if hidden {
			u.made, seen[u] = nil, true
		}
		if hidden || !in[u] && s.lags(u) && len(s.older(u, now)) > 0 {
			u.keep = s.object(u)
			out = append(out, u)
		}
	}
	return out
}

// came returns the files that these use, and that their code in the program
// doesn't.
func (s *Session) came(units []*unit, errs []error) map[string]version {
	out := map[string]version{}
	for i, u := range units {
		if errs[i] == nil && u.live().made != nil {
			for f, is := range u.last.made {
				if _, ok := u.live().made[f]; !ok {
					out[f] = is
				}
			}
		}
	}
	return out
}

// hidden reports whether a unit may now get one of these in place of a header
// of the same name. by remembers which of them a file names.
func (v *view) hidden(u *unit, came map[string]version, by map[string][]string) bool {
	its := u.files()
	return slices.ContainsFunc(its, func(f string) bool {
		if _, ok := by[f]; !ok {
			by[f] = v.named([]string{f}, came)[1:]
		}
		return slices.ContainsFunc(by[f], func(c string) bool { return !slices.Contains(its, c) })
	})
}

// lags reports whether the program may lack something of a unit.
func (s *Session) lags(u *unit) bool {
	return u.pending || u.waiting || u.was.file != nil || u.last.made == nil ||
		slices.ContainsFunc(s.modules(), func(m *module) bool { return m.prog.Unsure[u.Source] != nil })
}

// tie gives an error to the units that can't go in without one that has a
// mistake.
func (s *Session) tie(units []*unit, errs []error) {
	now, by := madeFrom(units, errs), map[string]error{}
	keep := func(u *unit, why func(file string) error) {
		for _, f := range s.older(u, now) {
			if by[f] == nil {
				by[f] = why(f)
			}
		}
	}
	for i, u := range units {
		if err := errs[i]; err != nil {
			keep(u, func(f string) error {
				if errors.As(err, new(*CompileError)) {
					return &Held{f, u.Source, err}
				}
				return err
			})
		}
	}
	for more := len(by) > 0; more; {
		more = false
		for i, u := range units {
			if at := slices.IndexFunc(u.files(), func(f string) bool { return by[f] != nil }); errs[i] == nil && at >= 0 {
				err := by[u.files()[at]]
				errs[i], more = err, true
				keep(u, func(string) error { return err })
			}
		}
	}
}

// before reports whether the files of a save that a unit uses are again as the
// program has them, so that a mistake in it isn't from this save.
func (s *Session) before(u *unit, files map[string]bool) bool {
	var its []string
	for _, f := range u.files() {
		if files[f] {
			its = append(its, f)
		}
	}
	return len(its) > 0 && s.part(u) && len(s.older(u, versions(its))) == 0
}

// brings adds the files that the program gets another version of with these
// units: a save that didn't go in may have changed them.
func (q *search) brings(files map[string]bool, units []*unit, joined []string) map[string]bool {
	for _, u := range units {
		for _, f := range q.older(u, madeFrom([]*unit{u}, []error{nil})) {
			files[f] = true
		}
	}
	v := q.view()
	for _, src := range joined {
		u := q.unit(src)
		for f, is := range madeFrom([]*unit{u}, []error{nil}) {
			files[f] = files[f] || !v.since(f, q.exe.built.UnixNano(), is)
		}
	}
	maps.DeleteFunc(files, func(_ string, is bool) bool { return !is })
	return files
}

// apart returns why files can't join the program with these units, or nil.
func (q *search) apart(units []*unit, joined []string) error {
	in := map[*unit]bool{}
	for _, u := range units {
		in[u] = true
	}
	var more []*unit
	for _, src := range joined {
		if u := q.unit(src); !in[u] {
			in[u], more = true, append(more, u)
		}
	}
	if len(more) == 0 {
		return nil
	}
	now := madeFrom(more, make([]error, len(more)))
	for _, u := range q.units {
		if in[u] || !q.lags(u) {
			continue
		} else if c := q.change(u.Source); c != nil && c.New == nil {
			continue
		}
		if f := q.older(u, now); len(f) > 0 && u.mistake != nil {
			return &Held{f[0], u.Source, u.mistake}
		} else if len(f) > 0 {
			return &link.Restart{Reasons: []string{fmt.Sprintf("%s changed, and the program has %s as it was before", filepath.Base(f[0]), filepath.Base(u.Source))}}
		}
	}
	return nil
}

// lone is a function that no file has any more. What still uses it goes on with
// its old code.
type lone struct {
	source string
	made   map[string]version // the headers that the code is from
}

// lost lists those that each module has after the patches. If a header changes
// now that one was made from, it says who uses it: a build would fail, and the
// program would have two versions of the header.
func (q *search) lost(units []*unit, patches []*link.Patch) (all []map[string]*lone, why, names []string) {
	all = make([]map[string]*lone, len(patches))
	if !slices.ContainsFunc(patches, func(p *link.Patch) bool { return len(p.Lost) > 0 }) {
		return all, nil, nil
	}
	units = slices.Concat(units, q.more)
	now, v := madeFrom(units, make([]error, len(units))), q.view()
	files := map[string]*obj.File{}
	for i, m := range slices.Backward(q.mods) {
		maps.Copy(files, m.prog.Objects)
		for _, c := range q.parts[i].Changes {
			files[c.Source] = c.New
		}
	}
	for i, p := range patches {
		m, its := q.mods[i], map[string]*lone{}
		for _, n := range p.Lost {
			l := m.lone[n]
			for _, b := range q.behind[i] {
				if l == nil && defines(m.prog.Objects[b.unit.Source], n) {
					l = &lone{b.unit.Source, maps.Clone(b.unit.live().made)}
					delete(l.made, l.source)
				}
			}
			if l == nil {
				continue
			}
			its[n] = l
			if !slices.ContainsFunc(slices.Collect(maps.Keys(l.made)), func(f string) bool { is, ok := now[f]; return ok && !v.same(f, l.made[f], is) }) {
				continue
			}
			for _, src := range slices.Sorted(maps.Keys(files)) {
				if f := files[src]; f != nil && len(uses(f, func(u string) bool { return u == n })) > 0 {
					why, names = append(why, fmt.Sprintf("%s is gone, but %s still uses it", n, filepath.Base(src))), append(names, n)
				}
			}
		}
		all[i] = its
	}
	return all, why, names
}

func defines(f *obj.File, name string) bool {
	return f != nil && f.Defs[name] != nil && f.Defs[name].Atom != nil && f.Defs[name].Global
}

// uses returns what a file needs from others, of the names that count.
func uses(f *obj.File, counts func(name string) bool) []string {
	names := map[string]bool{}
	for _, a := range f.Atoms {
		for _, r := range a.Relocs {
			if r.Sym != nil && r.Sym.Atom == nil && counts(r.Sym.Name) {
				names[r.Sym.Name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(names))
}
