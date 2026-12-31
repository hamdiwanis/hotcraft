package link

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mangle"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Compilers number the lambdas and unnamed structs of a function, and any edit
// can change the numbers. The program may hold closures, in a std::function for
// example, that call their body by its name. So the unnamed types of a changed
// file are matched with those the program has, by what they are, and get their
// numbers. New ones get numbers that the program hasn't seen.

// kind is an unnamed type, in the program or in a new object.
type kind struct {
	*obj.Unnamed
	file          *obj.File
	all           map[string]*obj.Unnamed
	content, code string
	first         string // the initial values of its static variables
	pair          *kind  // its counterpart
	twin          bool   // others are just like it, and which is which was a guess
	removed       bool   // a lambda that isn't in the source anymore
	taker         string // the file that has it now
}

func (k *kind) lambda() bool { return len(k.Bodies) > 0 }

// what describes the lambda's code, or the functions made for another type.
func (k *kind) what() string {
	if k.content == "" {
		k.content = k.Class + "\n" + k.Captures + "\n" + k.file.Content(k.Unnamed, k.all)
	}
	return k.content
}

// own is the same without the other lambdas that it uses.
func (k *kind) own() string {
	if k.code == "" {
		k.code = k.Class + "\n" + k.Captures + "\n" + k.file.Content(k.Unnamed, nil)
	}
	return k.code
}

// from is where the source has it, and state how its static variables begin. They
// tell those with the same code apart.
func (k *kind) from() string { return k.Before + "\n" + k.Text }

func (k *kind) state() string {
	if k.first == "" {
		k.first = k.file.State(k.Unnamed)
	}
	return k.first
}

func (k *kind) like(o *kind) bool { return k.from() == o.from() && k.state() == o.state() }

// before compares two places in a file, if they are known.
func (k *kind) before(o *kind) (is, known bool) {
	if k.Line == 0 || o.Line == 0 || k.File != o.File {
		return false, false
	}
	if c := cmp.Or(cmp.Compare(k.Line, o.Line), cmp.Compare(k.Column, o.Column)); c != 0 {
		return c < 0, true
	}
	return k.Compiled < o.Compiled, k.Kind == o.Kind
}

func inOrder(a, b *kind) int {
	return cmp.Or(cmp.Compare(filepath.Base(a.File), filepath.Base(b.File)), cmp.Compare(a.File, b.File),
		cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column), cmp.Compare(a.Compiled, b.Compiled), cmp.Compare(a.Class, b.Class))
}

// match finds the counterparts of the types in one scope. It returns why it
// can't, or "".
func match(old, new []*kind, carry bool) string {
	slices.SortFunc(old, inOrder)
	slices.SortFunc(new, inOrder)
	find := matchCode
	if carry && len(old) > 0 {
		find = matchPlaces
	}
	if why := find(old, new); why != "" {
		return why
	}
	if doubtful(old, new) || exchanged(old, new) {
		return "several lambdas changed at once, and hotcraft can't tell them apart: %s"
	}
	return ""
}

// exchanged reports whether lambdas with the same code may have changed places,
// and with that their static variables. Those without any only become twins.
func exchanged(old, new []*kind) bool {
	for _, n := range new {
		o := n.pair
		if o == nil || !o.lambda() || n.like(o) && n.Text != "" {
			continue
		}
		for _, other := range old {
			if other == o || other.what() != o.what() {
				continue
			}
			is := func(by func(*kind) string) bool {
				return by(n) != by(o) && by(n) == by(other) && (other.pair == nil || by(other.pair) != by(other))
			}
			unknown := (n.Text == "" || o.Text == "") && o.state() == other.state() && !sameAround(o, n)
			if !unknown && !is((*kind).from) && !is((*kind).state) {
				continue
			}
			if n.twin = true; n.HasState {
				return true
			}
		}
	}
	return false
}

// sameAround reports whether the function that a lambda is in didn't change.
func sameAround(o, n *kind) bool {
	return n.In != "" && o.file.Does(o.In) == n.file.Does(n.In)
}

// doubtful reports whether the source doesn't confirm the pairs. Two constants
// that change places make the code of one lambda that of another.
func doubtful(old, new []*kind) bool {
	at := map[*kind]int{}
	for _, l := range [][]*kind{old, new} {
		for i, k := range l {
			at[k] = i
		}
	}
	for _, n := range new {
		o := n.pair
		if o == nil || !o.lambda() {
			continue
		}
		for _, other := range old {
			if other == o || other.Class != o.Class || other.Captures != o.Captures || other.what() == o.what() {
				continue
			}
			if n.Text != o.Text && n.Text != "" && n.Text == other.Text {
				return true
			}
			moved := other.pair != nil && (at[o] < at[other]) != (at[n] < at[other.pair])
			if moved && (n.Text == "" || n.Text != o.Text || n.Text == other.Text) {
				return true
			}
		}
	}
	return false
}

// matchPlaces is for a save with a new layout. That changes code that nobody
// edited, so the code doesn't tell which lambda is which.
func matchPlaces(old, new []*kind) string {
	const unclear = "a layout changed, and hotcraft can't tell the lambdas apart: %s"
	if len(old) != len(new) {
		return unclear
	}
	groups := map[string][2][]*kind{}
	for i, o := range old {
		n := new[i]
		switch {
		case o.lambda() != n.lambda() || o.Class != n.Class:
			return unclear
		case o.Captures != n.Captures:
			return "the captures of a lambda changed: %s"
		}
		o.pair, n.pair, n.twin = n, o, o.twin
		if g := groups[o.Class]; o.what() != n.what() && o.twin {
			return unclear
		} else if o.Text == "" || o.Text != n.Text {
			groups[o.Class] = [2][]*kind{append(g[0], o), append(g[1], n)}
		}
	}
	for _, g := range groups {
		if !inPlace(g[0], g[1]) {
			return unclear
		}
	}
	return ""
}

func matchCode(old, new []*kind) string {
	pair := func(o, n *kind) { o.pair, n.pair, n.twin = n, o, o.twin }
	groups := func(by func(*kind) string) map[string][2][]*kind {
		out := map[string][2][]*kind{}
		for i, l := range [][]*kind{old, new} {
			for _, k := range l {
				if k.pair == nil {
					g := out[by(k)]
					g[i] = append(g[i], k)
					out[by(k)] = g
				}
			}
		}
		return out
	}

	// Those that didn't change. If none was added or removed, their place in the
	// source tells several alike apart, or else the order.
	for _, g := range groups((*kind).what) {
		if len(g[0]) != len(g[1]) {
			continue
		}
		for _, o := range g[0] {
			if i := slices.IndexFunc(g[1], func(n *kind) bool { return n.pair == nil && n.like(o) }); i >= 0 {
				pair(o, g[1][i])
			}
		}
		paired := func(k *kind) bool { return k.pair != nil }
		left := slices.DeleteFunc(g[1], paired)
		for i, o := range slices.DeleteFunc(g[0], paired) {
			pair(o, left[i])
		}
	}
	if len(old) == len(new) {
		for i, o := range old {
			if n := new[i]; o.pair == nil && n.pair == nil && o.what() == n.what() {
				pair(o, n)
			}
		}
	}
	for _, g := range groups((*kind).what) {
		if len(g[0]) == 0 || len(g[1]) == 0 {
			continue
		}
		for _, k := range slices.Concat(g[0], g[1]) {
			if k.twin = true; k.HasState {
				return alikeLambdas
			}
		}
		for i := range min(len(g[0]), len(g[1])) {
			pair(g[0][i], g[1][i])
		}
	}
	for _, g := range groups((*kind).own) {
		if len(g[0]) == 1 && len(g[1]) == 1 && g[0][0].lambda() {
			pair(g[0][0], g[1][0])
		}
	}

	// Those with new code: the only ones of their type in the same place among
	// those that didn't change.
	var fixed []*kind
	for _, o := range old {
		if o.pair != nil {
			fixed = append(fixed, o)
		}
	}
	for _, g := range groups(func(k *kind) string {
		s := k.Class + "\n" + k.Captures
		for _, f := range fixed {
			if k.file != f.file {
				f = f.pair
			}
			s += fmt.Sprintln(k.before(f))
		}
		return s
	}) {
		if len(g[0]) != len(g[1]) || g[0][0].lambda() && g[0][0].Captures == "" || !inPlace(g[0], g[1]) {
			continue
		}
		for i, o := range g[0] {
			if o.twin {
				return "a lambda changed, and there were others just like it: %s"
			}
			pair(o, g[1][i])
		}
	}

	// If some are left on both sides, they may be the same ones.
	for _, o := range old {
		for _, n := range new {
			switch {
			case o.pair != nil || n.pair != nil || o.lambda() != n.lambda():
			case o.lambda() && (o.Captures == "" || n.Captures == ""):
				return "a lambda changed, and there is no debug information about its captures: %s"
			case !o.lambda():
				return "several unnamed types changed at once, and hotcraft can't tell them apart: %s"
			case o.Class == n.Class && o.Captures != n.Captures:
				return "the captures of a lambda changed: %s"
			case o.Class != n.Class:
				return "the parameters of a lambda changed: %s"
			default:
				return "several lambdas changed at once, and hotcraft can't tell them apart: %s"
			}
		}
	}
	return ""
}

// inPlace reports whether changed types are still in the same order: each has
// more in common with the one in its place than with any other.
func inPlace(old, new []*kind) bool {
	n := len(old)
	alike := func(l []*kind) bool {
		return !slices.ContainsFunc(l, func(k *kind) bool { return k.what() != l[0].what() })
	}
	if n == 1 || alike(old) && alike(new) {
		return true
	}
	var has [2][]map[string]bool
	for i, l := range [][]*kind{old, new} {
		for _, k := range l {
			has[i] = append(has[i], k.file.Features(k.Unnamed))
		}
	}
	return ownPlace(has[0], has[1])
}

// ownPlace compares what changed types have by their places.
func ownPlace(old, new []map[string]bool) bool {
	n, has := len(old), [2][]map[string]bool{old, new}
	count := map[string]int{} // what all of them have says nothing
	for _, l := range has {
		for _, f := range l {
			for x := range f {
				count[x]++
			}
		}
	}
	common := func(i, j int) float64 {
		both, all := 0, 0
		for x := range has[0][i] {
			if count[x] < 2*n {
				all++
				if has[1][j][x] {
					both++
				}
			}
		}
		for x := range has[1][j] {
			if count[x] < 2*n && !has[0][i][x] {
				all++
			}
		}
		return float64(both) / float64(max(all, 1))
	}
	for i := range n {
		for j := range n {
			if i != j && common(i, i) < 1.5*max(common(i, j), common(j, i), 0.1) {
				return false
			}
		}
	}
	return true
}

// save matches the types of one save's files in one module.
type save struct {
	*Program
	others []*Program
	read   map[*obj.File]map[string][]*kind // by scope
	unread map[*obj.File][]string
	carry  bool
	files  []Change
	shared map[string]int  // numbers of the types that several files can have, in any module
	given  map[string]bool // types that have their number
}

const alikeLambdas = "a lambda was added or removed, and others with static variables are just like it: %s"

const goneLambda = "a layout changed, and a lambda that was removed may still use the old one: %s"

// Match gives the unnamed types of changed files the numbers that they have in
// each module: it puts files with those into the changes. It returns why files
// can't be patched, if so.
//
// Optimised files keep the compiler's numbers, and a save that changes them is
// refused: such a file doesn't have the code of every lambda.
func Match(parts []Part) []string {
	shared := map[string]int{}
	carry := slices.ContainsFunc(parts, func(p Part) bool {
		return slices.ContainsFunc(p.Changes, func(c Change) bool { return c.Carry })
	})
	var reasons []string
	for i := range parts {
		p := &parts[i]
		s := &save{Program: p.Program, carry: carry, read: map[*obj.File]map[string][]*kind{}, unread: map[*obj.File][]string{}, shared: shared, given: map[string]bool{}}
		for _, o := range parts {
			if o.Program != p.Program {
				s.others = append(s.others, o.Program)
			}
		}
		p.Changes = append(p.Changes, p.takers(p.Changes)...)
		s.files, p.paired = p.Changes, map[string]map[string]string{}
		for _, why := range s.all() {
			if !slices.Contains(reasons, why) {
				reasons = append(reasons, why)
			}
		}
	}
	return reasons
}

func (s *save) all() []string {
	if s.carry {
		for _, l := range s.gone {
			for _, k := range l {
				if k.removed {
					return []string{fmt.Sprintf(goneLambda, where(l))}
				}
			}
		}
	}
	var reasons []string
	next := map[string]*obj.File{}
	for _, c := range s.files {
		if next[c.Source] = nil; c.New != nil {
			next[c.Source] = c.New.Compiled()
		}
	}
	made := map[obj.Label]string{} // by macros, in functions that several files can have
	for i := range s.files {
		c := &s.files[i]
		if c.matched = nil; c.New == nil {
			continue
		}
		if c.New = c.New.Compiled(); s.Unsure[c.Source] != nil {
			continue
		}
		f, err := s.Call(c.Source, c.New, next)
		if err != nil {
			reasons = append(reasons, err.Error())
			continue
		}
		c.New = f
		for l, n := range f.Called() {
			if d := cmp.Or(f.Defs[l.In], f.Defs["_"+l.In]); d == nil || !d.Weak {
				continue
			} else if was, ok := made[l]; ok && was != n {
				reasons = append(reasons, fmt.Sprintf(unclearMade, "the names of variables like "+n+" in "+l.In))
			}
			made[l] = n
		}
	}
	for _, spare := range []bool{false, true} {
		for i := range s.files {
			c := &s.files[i]
			old := s.Objects[c.Source]
			if (old == nil) != spare || s.Optimised[c.Source] || s.Unsure[c.Source] != nil {
				continue
			}
			if old != nil && old.Compiled() == c.New.Compiled() {
				c.New = old
				continue
			}
			why := s.match(c)
			if spare {
				s.doubts = with(s.doubts, c.Source, why)
			} else if why != "" {
				reasons = append(reasons, why)
			}
		}
	}
	return reasons
}

// takers returns the spare files that may take over functions which this save
// takes out of others.
func (p *Program) takers(changes []Change) (out []Change) {
	for _, src := range slices.Sorted(maps.Keys(p.Spare)) {
		if slices.ContainsFunc(changes, func(c Change) bool { return c.Source == src }) {
			continue
		}
		f := p.Spare[src]
		if slices.ContainsFunc(changes, func(c Change) bool {
			old := p.Objects[c.Source]
			return old != nil && slices.ContainsFunc(slices.Collect(maps.Keys(f.Defs)), func(n string) bool {
				return strong(f, n) && strong(old, n) && !defines(c.New, n)
			})
		}) {
			out = append(out, Change{Source: src, New: f, Stray: true, taker: true})
		}
	}
	return out
}

func own(u *mangle.Unnamed) int { return u.Number }

// types lists a file's types by scope, with the numbers it has now.
func (s *save) types(f *obj.File) map[string][]*kind {
	if s.read[f] == nil {
		all, unread := f.Unnamed()
		out := map[string][]*kind{}
		for _, u := range all {
			scope := u.Scope(own)
			out[scope] = append(out[scope], &kind{Unnamed: u, file: f, all: all})
		}
		s.read[f], s.unread[f] = out, unread
	}
	return s.read[f]
}

// key identifies a type in the program. Shared ones are the same in all files.
func key(source string, shared bool, id string) string {
	if shared {
		return id
	}
	return source + "\n" + id
}

func (s *save) match(c *Change) string {
	source, f := c.Source, c.New
	was := s.Objects[source]
	if was == nil {
		was = &obj.File{}
	}
	if f == nil {
		f = &obj.File{}
	}
	old, new := s.types(was), s.types(f)
	numbers := map[string]int{}
	number := func(u *mangle.Unnamed) int {
		if n, ok := numbers[u.ID(own)]; ok {
			return n
		}
		return u.Number
	}
	renumbered := false
	known := map[string]bool{}
	// A scope can have other types in its name. Theirs are shorter.
	for _, raw := range slices.SortedFunc(maps.Keys(new), func(a, b string) int { return cmp.Or(len(a)-len(b), strings.Compare(a, b)) }) {
		list := new[raw]
		scope := list[0].Scope(number)
		has, elsewhere, from := old[scope], false, source
		known[scope] = true
		if has == nil {
			has, from = s.moved(source, scope)
		}
		if has == nil {
			has, from = s.elsewhere(source, list, number), source
			elsewhere = true
		}
		for _, k := range has {
			k.twin = s.twins[key(from, k.Shared, k.ID)]
		}
		if has == nil && !s.carry && s.namesakes(list, number) {
			// they have their counterparts
		} else if why := match(has, list, s.carry); why != "" {
			if !elsewhere || s.carry || slices.ContainsFunc(has, func(k *kind) bool { return k.Number != k.Compiled }) {
				return fmt.Sprintf(why, where(list))
			}
			// The same source compiled a little differently. The compiler's
			// numbers are the same in every file.
			for _, k := range list {
				k.pair = k
			}
		}
		// Parameters can have other types in their names too.
		slices.SortStableFunc(list, func(a, b *kind) int { return len(a.ID) - len(b.ID) })
		for _, k := range list {
			if k.pair != nil {
				numbers[k.ID] = k.pair.Number
				s.given[key(source, k.Shared, k.pair.ID)] = true
				if from != source {
					k.pair.taker = source
					s.paired[source] = with(s.paired[source], k.pair.ID, from)
				}
			}
		}
		for _, k := range list {
			id := fmt.Sprint(scope, "\n", k.Unnamed.Unnamed.Class(number), k.Compiled)
			n, ok := s.shared[id]
			switch ok = ok && k.Shared; {
			case k.pair != nil && ok && n != k.pair.Number:
				return "a lambda changed in different ways in the files that have it: " + where(list)
			case k.pair == nil && ok:
				numbers[k.ID] = n
			case k.pair == nil:
				if n = s.fresh(source, k, has, number); n < 0 {
					return fmt.Sprintf(alikeLambdas, where(list))
				}
				numbers[k.ID] = n
			}
			if k.Shared {
				s.shared[id] = numbers[k.ID]
			}
			renumbered = renumbered || numbers[k.ID] != k.Number
		}
	}
	for scope, l := range old {
		if s.carry && !known[scope] && slices.ContainsFunc(l, (*kind).lambda) {
			return fmt.Sprintf(goneLambda, where(l))
		}
	}
	if u := s.unread[f]; len(u) > 0 && (renumbered || !slices.Equal(u, s.unread[was])) {
		return "a lambda was added, removed or moved, and hotcraft can't read the name " + u[0]
	}
	if c.New != nil {
		c.New = f.Renumber(numbers)
	}
	c.matched = func() {
		if s.Objects[source] != nil || len(old) > 0 {
			s.keep(source, old, new, number)
		}
	}
	return ""
}

// moved returns the types of a scope that is in this file now, if one other
// file had it, and that file.
func (s *save) moved(source, scope string) (out []*kind, from string) {
	for _, c := range s.files {
		old := s.Objects[c.Source]
		if c.Source == source || old == nil || s.Optimised[c.Source] || c.New != nil && (c.New.Compiled() == old.Compiled() || s.types(c.New.Unnumbered())[scope] != nil) {
			continue
		}
		l := s.types(old)[scope]
		if l == nil || slices.ContainsFunc(l, func(k *kind) bool { return k.Shared || k.taker != "" }) {
			continue
		}
		if out != nil {
			return nil, ""
		}
		out, from = l, c.Source
	}
	return out, from
}

// keep remembers what the next saves need to know about types that aren't in
// the source anymore, or can't be told apart for sure.
func (s *save) keep(source string, old, new map[string][]*kind, number mangle.Numbers) {
	if s.twins == nil {
		s.twins = map[string]bool{}
	}
	has := map[string]bool{}
	for _, l := range new {
		for _, k := range l {
			id := k.Unnamed.Unnamed.ID(number)
			has[id] = true
			if k.twin {
				s.twins[key(source, k.Shared, id)] = true
			}
		}
	}
	s.leave(source, old, has)
}

// leave remembers the types of a file that the program has, but not the source:
// all but those in has.
func (p *Program) leave(source string, types map[string][]*kind, has map[string]bool) {
	if p.gone == nil {
		p.gone = map[string][]*kind{}
	}
	var left []*kind
	for _, l := range types {
		for _, k := range l {
			if !has[k.ID] && p.Objects[k.taker] == nil {
				k.what() // while those that it uses are still complete
				k.state()
				left = append(left, k)
			}
		}
	}
	for _, k := range left {
		k.removed = k.lambda()
		k.file, k.all, k.pair, k.Bodies, k.Symbols = nil, nil, nil, nil, nil
	}
	p.gone[source] = append(slices.DeleteFunc(p.gone[source], func(k *kind) bool {
		return has[k.ID] || slices.ContainsFunc(left, func(l *kind) bool { return l.ID == k.ID })
	}), left...)
}

// arrived remembers the new types of a file that is loaded, in case it can't go
// live: new globals hold closures already.
func (p *Program) arrived(c Change) {
	s := &save{Program: p, read: map[*obj.File]map[string][]*kind{}, unread: map[*obj.File][]string{}}
	p.leave(c.Source, s.types(c.New), types(p.Objects[c.Source]))
}

func types(f *obj.File) map[string]bool {
	out := map[string]bool{}
	if f != nil {
		all, _ := f.Unnamed()
		for id := range all {
			out[id] = true
		}
	}
	return out
}

// fresh returns a number for a type that isn't in the file's last version. If
// the program had it before, it gets its number back. It returns -1 if it could be
// one of several with static variables.
func (s *save) fresh(source string, k *kind, has []*kind, number mangle.Numbers) int {
	as := func(n int) mangle.Numbers {
		return func(u *mangle.Unnamed) int {
			if u.ID(own) == k.ID {
				return n
			}
			return number(u)
		}
	}
	taken := func(id string) bool {
		return s.given[key(source, k.Shared, id)] || slices.ContainsFunc(has, func(o *kind) bool { return o.ID == id })
	}
	n, clear := -1, true
	for _, g := range s.gone[source] {
		if g.what() == k.what() && g.ID == k.Unnamed.Unnamed.ID(as(g.Number)) && !taken(g.ID) {
			if g.like(k) {
				n, clear = g.Number, true
				break
			}
			n, clear = g.Number, n < 0
		}
	}
	other := has == nil && !k.Shared // it may have been in another file
	if n < 0 && other {
		n, clear = s.homecoming(source, k, as)
	}
	if !clear && k.HasState {
		return -1
	}
	for try := k.Number; n < 0; try++ {
		id := k.Unnamed.Unnamed.ID(as(try))
		if taken(id) || s.wasIn(source, id) || other && slices.ContainsFunc(slices.Collect(maps.Keys(s.gone)), func(src string) bool { return s.wasIn(src, id) }) {
			continue
		}
		if !slices.ContainsFunc(k.Symbols, func(y *obj.Sym) bool {
			name := k.file.Numbered(y.Name, as(try))
			return s.table(source, y.Global)[name] != nil || y.Global && slices.ContainsFunc(s.others, func(p *Program) bool { return p.Globals[name] != nil })
		}) {
			n = try
		}
	}
	s.given[key(source, k.Shared, k.Unnamed.Unnamed.ID(as(n)))] = true
	return n
}

// wasIn reports whether a type was in a file before.
func (p *Program) wasIn(source, id string) bool {
	return slices.ContainsFunc(p.gone[source], func(k *kind) bool { return k.ID == id })
}

// homecoming returns the number of a type that another file had before, or -1.
// clear is false if it could be one of several. The same source can become other
// code in another file.
func (s *save) homecoming(source string, k *kind, as func(int) mangle.Numbers) (n int, clear bool) {
	for _, alike := range []func(*kind) bool{
		func(g *kind) bool { return g.what() == k.what() && g.like(k) },
		func(g *kind) bool { return g.what() == k.what() },
		func(g *kind) bool {
			return k.Text != "" && g.Text == k.Text && g.Class == k.Class && g.Captures == k.Captures
		},
	} {
		n, from := -1, ""
		for _, src := range slices.Sorted(maps.Keys(s.gone)) {
			for _, g := range s.gone[src] {
				if src == source || g.Shared || !alike(g) || g.ID != k.Unnamed.Unnamed.ID(as(g.Number)) || s.given[key(source, false, g.ID)] || s.wasIn(source, g.ID) {
					continue
				}
				if n >= 0 {
					return -1, false
				}
				n, from = g.Number, src
			}
		}
		if n >= 0 {
			s.paired[source] = with(s.paired[source], k.Unnamed.Unnamed.ID(as(n)), from)
			return n, true
		}
	}
	return -1, true
}

// namesakes pairs the types of a function that is new in this module with those
// that another module has, if they have the same source. Then a later save can
// change both.
func (s *save) namesakes(list []*kind, number mangle.Numbers) bool {
	slices.SortFunc(list, inOrder)
	for _, p := range s.others {
		other := *s
		other.Program = p
		has := other.elsewhere("", list, number)
		slices.SortFunc(has, inOrder)
		if !slices.EqualFunc(has, list, func(o, k *kind) bool {
			return k.Shared && k.Text != "" && o.Text == k.Text && o.Class == k.Class && o.Captures == k.Captures &&
				!slices.ContainsFunc(o.Symbols, func(y *obj.Sym) bool { return s.Globals[y.Name] != nil })
		}) {
			continue
		}
		for i, k := range list {
			k.pair, k.twin = has[i], p.twins[key("", true, has[i].ID)]
		}
		return true
	}
	return false
}

// elsewhere returns the types of a scope that is new in this file, but not in
// the program: an inline function that another file uses too.
func (s *save) elsewhere(source string, list []*kind, number mangle.Numbers) []*kind {
	var names []string
	for _, k := range list {
		if k.Shared {
			names = append(names, k.file.Numbered(k.In, number))
			for _, y := range k.Symbols {
				names = append(names, k.file.Numbered(y.Name, number))
			}
		}
	}
	for _, src := range slices.Sorted(maps.Keys(s.Objects)) {
		f := s.Objects[src]
		if src == source || !slices.ContainsFunc(names, func(n string) bool { return f.Defs[n] != nil }) {
			continue
		}
		var out []*kind
		for _, k := range s.types(f)[list[0].Scope(number)] {
			if k.Shared {
				c := *k
				c.pair = nil
				out = append(out, &c)
			}
		}
		if out != nil {
			return out
		}
	}
	return nil
}

// where names what the types are in, for the user.
func where(l []*kind) string {
	for _, k := range l {
		if k.In != "" {
			return k.In
		}
	}
	for _, k := range l {
		if k.File != "" {
			return filepath.Base(k.File)
		}
	}
	return "outside of functions"
}
