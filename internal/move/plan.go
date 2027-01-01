package move

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Edit is a change to a function while a call of it runs.
type Edit struct {
	run      *Func // the code that runs
	old, new *Func // the last version and the one just saved, compiled alike
	to, from []int
	rows     []int     // of the old version, in the code that runs
	was, is  []*loop   // the loops of the old and the new version, outer ones first
	points   [][]point // by loop, outer ones first; the best first
	whys     []error   // why other places in each loop are none
	jump     int

	Whole   bool  // allows only jumps that are
	Entered []int // where calls of older versions get into the code that runs
}

// point is a place where one version can go on for the other: the start of a
// statement that every round of a loop passes. Rows are the same in all
// compiles of a version.
type point struct {
	old, new int // rows
}

// Jump leads from the running code to its new version.
type Jump struct {
	At, To int   // offsets in the two functions
	SP     int64 // where the stack pointer has to be, from the caller's
	// Whole means that no thread can be inside the bytes that a jump replaces:
	// they are one instruction.
	Whole bool
	// Prefixes is how many bytes should come before the jump so that no
	// instruction begins in its last byte, or at least no line. There is room for them.
	Prefixes int
}

// Plan is a way to move the running calls of a function.
type Plan struct {
	Target *Func
	Jumps  []Jump
	Back   []Register // to load before the jump
	Why    error      // what is in the way of the first loop that has no jump
	Deeper Depth
}

// Depth is how the stack of a running call grows, in bytes.
type Depth struct {
	More   int64 // in all
	Anyway int64 // because the new version needs that, too, when it's called
	Extra  int64 // how much deeper it is than such a call
}

// Register is one that the old code saved at its start. Off is its place from
// the caller's stack pointer.
type Register struct {
	Reg int
	Off int64
}

var (
	errCompiled = errors.New("it was compiled in another way")
	errRoom     = errors.New("there is no room for a jump in its loop")
)

// match finds each row of a in b, another compile of the same source. Rows
// that only set up the frame don't count.
func match(a, b *Func) ([]int, error) {
	real := func(f *Func) (out []int) {
		for r := range f.rows {
			for i, to := f.span(r); i < to; i++ {
				if !f.setsUp(i) {
					out = append(out, r)
					break
				}
			}
		}
		return out
	}
	x, y := real(a), real(b)
	if !slices.EqualFunc(x, y, func(i, j int) bool { return a.rows[i].file == b.rows[j].file && a.rows[i].line == b.rows[j].line }) {
		return nil, errCompiled
	}
	out := slices.Repeat([]int{-1}, len(a.rows))
	for n, r := range x {
		out[r] = y[n]
	}
	return out, nil
}

// NewEdit compares two versions of a function. run is what runs: the old
// version, maybe compiled in another way.
func NewEdit(run, old, new *Func) (*Edit, error) {
	e := &Edit{run: run, old: old, new: new, jump: 5}
	if run.arm {
		e.jump = 4
	}
	var err error
	if e.rows, err = match(old, run); err != nil {
		return nil, err
	}
	if old.vars == nil {
		if err := e.borrow(); err != nil {
			return nil, err
		}
	}
	if new.vars == nil && slices.Equal(old.Code, new.Code) {
		new.vars, new.inlined = old.vars, old.inlined // its file wasn't saved, only a constant in another one
	}
	if old.special() || new.special() {
		return nil, errors.New("it does something that hotcraft can't follow, such as setjmp or a computed goto")
	}
	if e.to, e.from, err = align(old, new); err != nil {
		return nil, err
	}
	e.find()
	return e, nil
}

// borrow gives the old version the variables of the code that runs, if they
// have the same places there.
func (e *Edit) borrow() error {
	if e.old.arm { // which places hold an address depends on the variables
		e.old.vars = e.run.vars
		e.old.bases()
		e.old.vars = nil
	}
	places := func(f *Func, r int) (out []int64) { // not of temporary values
		for _, p := range f.slots(r) {
			if !slices.Contains(out, p.off) && slices.ContainsFunc(e.run.vars, func(v *variable) bool { return v.holds(p.off) }) {
				out = append(out, p.off)
			}
		}
		return out
	}
	same := make([]span, len(e.run.rows)) // where its rows are in the old version
	for r, n := range e.rows {
		if n < 0 {
			continue
		}
		if !slices.Equal(places(e.old, r), places(e.run, n)) {
			return errCompiled
		}
		same[n] = span{e.old.rows[r].off, len(e.old.Code)}
		if r+1 < len(e.old.rows) {
			same[n].to = e.old.rows[r+1].off
		}
	}
	next := len(e.old.Code)
	for n, s := range slices.Backward(same) {
		if s.to == 0 { // only one of them has it
			same[n] = span{next, next}
		}
		next = same[n].from
	}
	at := func(off int) int {
		if off <= 0 {
			return 0
		} else if off >= len(e.run.Code) {
			return len(e.old.Code)
		}
		r := e.run.rowAt(off)
		return min(same[r].from+off-e.run.rows[r].off, max(same[r].to-1, same[r].from))
	}
	move := func(in []span) (out []span) {
		for _, s := range in {
			out = append(out, span{at(s.from), at(s.to)})
		}
		return out
	}
	for _, v := range e.run.vars {
		w := *v
		w.scope = move(v.scope)
		e.old.vars = append(e.old.vars, &w)
	}
	e.old.inlined = move(e.run.inlined)
	return nil
}

// callee returns what an external reference names, without underscores.
func callee(ref string) string {
	n, ok := strings.CutPrefix(ref, "extern ")
	if !ok {
		return ""
	}
	n, _, _ = strings.Cut(n, " ")
	return strings.TrimLeft(n, "_")
}

// special reports whether the function can be entered again in ways that its
// code doesn't show, or keeps track of its frame elsewhere.
func (f *Func) special() bool {
	return slices.ContainsFunc(f.ins, func(n ins) bool { return n.flow == computed }) || f.Reenters()
}

// Reenters is special but for computed jumps. A function that was read from the
// program doesn't tell.
func (f *Func) Reenters() bool {
	for _, r := range f.refs {
		switch n := callee(r); {
		case n == "setjmp", n == "sigsetjmp", n == "savectx", n == "vfork", n == "getcontext", n == "swapcontext":
			return true
		case strings.HasPrefix(n, "asan_"), strings.HasPrefix(n, "hwasan_"), strings.HasPrefix(n, "msan_"), strings.HasPrefix(n, "tsan_"):
			return true
		case strings.HasPrefix(r, "self ") && r != "self 0" && r != "self -4":
			return true // the address of a label
		}
	}
	return false
}

// ends reports whether a call never comes back, as far as its name shows it.
func (f *Func) ends(i int) bool {
	off := f.ins[i].off
	if !f.arm {
		off++
	}
	switch callee(f.refs[uint64(off)]) {
	case "Unwind_Resume", "cxa_throw", "cxa_rethrow", "cxa_bad_cast", "cxa_throw_bad_array_new_length", "ZSt9terminatev",
		"exit", "abort", "stack_chk_fail", "assert_fail", "assert_rtn", "chk_fail":
		return true
	}
	return false
}

type place struct {
	off    int64
	access access
	index  bool
	sp     bool
	raw    int64
	size   int64
}

// slots lists what a row uses of the frame, but for its set-up. How often
// depends on whether a switch uses a table.
func (f *Func) slots(r int) []place {
	var out []place
	for i, to := f.span(r); i < to; i++ {
		if off, s, ok := f.slot(i); ok && !f.setsUp(i) {
			if p := (place{off, s.access, s.index, s.sp, s.off, s.size}); !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// line says which line of the source an instruction is from.
func (f *Func) line(i int) int { return f.rows[max(f.rowAt(f.ins[i].off), 0)].line }

// find looks for the points of every loop.
func (e *Edit) find() {
	first := map[int]int{} // instruction to row
	for r := range e.old.rows {
		if i, _ := e.old.span(r); i < len(e.old.ins) && e.old.ins[i].off == e.old.rows[r].off {
			first[i] = r
		}
	}
	e.was, e.is = e.old.loops(), e.new.loops()
	for _, l := range e.was {
		if e.old.blocks[l.head].from < e.old.setup {
			continue
		}
		var ps []point
		why := errRoom
		for b := l.ends[0]; ; b = e.old.idom[b] {
			if !slices.ContainsFunc(l.ends, func(end int) bool { return !e.old.dominates(b, end) }) {
				for i := e.old.blocks[b].to - 1; i >= e.old.blocks[b].from; i-- {
					if r, ok := first[i]; ok {
						p, err := e.point(i, r)
						if err == nil {
							ps = append(ps, p)
						} else {
							why = err
						}
					}
				}
			}
			if b == l.head {
				break
			}
		}
		slices.Reverse(ps)
		e.points, e.whys = append(e.points, ps), append(e.whys, why)
	}
}

// point looks for the place of the new version that goes with a statement of the
// old one: the same statement, or if that changed or got a new one before it,
// where the new version goes on after what leads to it.
func (e *Edit) point(i, r int) (point, error) {
	p, err := e.same(i, r, e.to[i])
	if err == nil {
		return p, nil
	}
	if p, other := e.same(i, r, e.instead(i)); other == nil || e.to[i] < 0 {
		return p, other
	}
	return p, err
}

// same checks that a statement of the new version begins at instruction j,
// that nothing changed that ran before it, and that everything that changed
// comes after it, in another round if need be.
func (e *Edit) same(i, r, j int) (point, error) {
	if j < 0 || j >= len(e.new.ins) {
		return point{}, fmt.Errorf("line %d changed", e.old.line(i))
	}
	n := e.new.rowAt(e.new.ins[j].off)
	if n < 0 || e.new.rows[n].off != e.new.ins[j].off {
		return point{}, fmt.Errorf("line %d changed", e.old.line(i))
	}
	beforeOld, beforeNew := e.old.before(i), e.new.before(j)
	afterOld, afterNew := e.old.after(i), e.new.after(j)
	early := func(f *Func, i int) error {
		if f.arm && f.rowAt(f.ins[i].off) == 0 {
			return ErrMoved // a larger frame is set up in another way
		}
		return fmt.Errorf("line %d changed, and its loop doesn't come back there", f.line(i))
	}
	if !e.inside(i, j) {
		return point{}, early(e.new, j)
	}
	for k, m := range e.from {
		switch {
		case m < 0 && !e.new.setsUp(k) && (beforeNew[k] || !afterNew[k]):
			return point{}, early(e.new, k)
		case m >= 0 && beforeNew[k] != beforeOld[m]:
			return point{}, early(e.new, k)
		}
	}
	for k, m := range e.to {
		if m < 0 && !e.old.setsUp(k) && (beforeOld[k] || !afterOld[k]) {
			return point{}, early(e.old, k)
		}
	}
	if k := e.mixed(point{r, n}, beforeOld); k >= 0 {
		return point{}, early(e.new, k)
	}
	return point{r, n}, nil
}

// mixed looks for an instruction that ran before a point and uses another
// place in the new version, although it looks the same: two variables can have
// one name, and temporary values have none. It returns -1 if each place of the
// old version stands for one of the new one.
func (e *Edit) mixed(p point, ran []bool) int {
	type part struct { // of the frame
		v   *variable
		off int64 // if there is none
	}
	to, from := map[part]part{}, map[part]part{}
	pair := func(a, b part) bool {
		x, had := to[a]
		y, has := from[b]
		to[a], from[b] = b, a
		return (a.v == nil) == (b.v == nil) && (!had || x == b) && (!has || y == a)
	}
	was, is := e.old.live(p.old, e.old.around(p.old, nil)), e.new.live(p.new, e.new.around(p.new, nil))
	olds := count(was)
	for name, vs := range count(is) {
		if len(olds[name]) == len(vs) {
			for i, v := range vs {
				pair(part{v: olds[name][i]}, part{v: v})
			}
		}
	}
	whole := func(f *Func) (starts []int64) { // of temporary objects
		for i := range f.ins {
			if off, s, ok := f.slot(i); ok && (s.access&addr != 0 || s.index) && !f.setsUp(i) && f.at(f.ins[i].off, off) == nil {
				starts = append(starts, off)
			}
		}
		return starts
	}
	old, new := whole(e.old), whole(e.new)
	// object returns the temporary object that a place may be in.
	object := func(f *Func, starts []int64, off int64) int64 {
		best := off
		for _, s := range starts {
			if s <= off && (best == off || s > best) && !slices.ContainsFunc(f.vars, func(v *variable) bool { return !v.lost && v.off > s && v.off <= off }) {
				best = s
			}
		}
		return best
	}
	for i, k := range e.to {
		if k < 0 || !ran[i] || e.old.setsUp(i) {
			continue
		}
		off, s, ok := e.old.slot(i)
		off2, s2, ok2 := e.new.slot(k)
		if !ok || !ok2 {
			if ok != ok2 {
				return k
			}
			continue
		}
		v, w := e.old.at(e.old.ins[i].off, off), e.new.at(e.new.ins[k].off, off2)
		if v != nil || w != nil {
			_, had := from[part{v: w}]
			if !had && slices.Contains(is, w) || !pair(part{v: v}, part{v: w}) {
				return k // or the old version had no such variable here
			}
			continue
		}
		a, b := object(e.old, old, off), object(e.new, new, off2)
		if s.size != s2.size || off-a != off2-b {
			return k
		}
		for n := range max(s.size, 1) {
			if !pair(part{off: off + n}, part{off: off2 + n}) {
				return k
			}
		}
	}
	return -1
}

// inside reports whether instruction j is as deep in the loops of the new
// version as instruction i is in those of the old one. A new statement before
// the loop may begin with the same instruction as the first one in it.
func (e *Edit) inside(i, j int) bool {
	var l *loop
	for _, o := range e.was {
		if o.blocks[e.old.of[i]] {
			l = o
		}
	}
	var home *loop // the smallest one with the most of its instructions
	most := 0
	for _, n := range e.is {
		count := 0
		for b := range l.blocks {
			for k := e.old.blocks[b].from; k < e.old.blocks[b].to; k++ {
				if k != i && e.to[k] >= 0 && n.blocks[e.new.of[e.to[k]]] {
					count++
				}
			}
		}
		if count >= most {
			home, most = n, count
		}
	}
	return home != nil && home.blocks[e.new.of[j]]
}

// instead returns where the new version goes on when the old one gets to
// instruction i, or -1 if it isn't one place.
func (e *Edit) instead(i int) int {
	last := []int{i - 1}
	if b := &e.old.blocks[e.old.of[i]]; b.from == i {
		last = nil
		for _, p := range b.pred {
			last = append(last, e.old.blocks[p].to-1)
		}
	}
	out := -1
	for n, q := range last {
		if q < 0 {
			return -1
		}
		falls := q+1 == i && e.old.ins[q].flow != jump
		for falls && q > 0 && e.old.setsUp(q) && e.old.ins[q-1].flow == next {
			q--
		}
		j := e.to[q]
		switch {
		case j < 0:
			return -1
		case falls:
			for j++; j < len(e.new.ins) && e.new.setsUp(j); {
				j++
			}
		case e.old.index(e.old.ins[q].to) != i || e.old.ins[q].flow != jump && e.old.ins[q].flow != branch:
			return -1 // an exception
		default:
			j = e.new.index(e.new.ins[j].to)
		}
		if n > 0 && j != out {
			return -1
		}
		out = j
	}
	return out
}

// live returns the variables that may have a value at a row: those declared
// before it, and those of the loops around it, wherever they are declared.
func (f *Func) live(r int, loops [][]int) []*variable {
	at := f.rows[r]
	var out []*variable
	for _, v := range f.vars {
		if !inside(v.scope, at.off) {
			continue
		}
		is := v.line <= at.line || v.elsewhere || at.file != f.rows[0].file
		for _, rows := range loops {
			last, all := 0, true
			for _, r := range rows {
				last = max(last, f.rows[r].line)
				all = all && inside(v.scope, f.rows[r].off)
			}
			is = is || all && v.line <= last
		}
		if is {
			out = append(out, v)
		}
	}
	return out
}

// around returns the rows of the loops that a row is in, as another compile
// numbers them if as isn't nil.
func (f *Func) around(r int, as []int) [][]int {
	var out [][]int
	for _, l := range f.loops() {
		if !l.blocks[f.of[f.start(r)]] {
			continue
		}
		var rows []int
		for b := range l.blocks {
			for i := f.blocks[b].from; i < f.blocks[b].to; i++ {
				n := f.rowAt(f.ins[i].off)
				if as != nil {
					n = as[n]
				}
				if n >= 0 && !slices.Contains(rows, n) {
					rows = append(rows, n)
				}
			}
		}
		out = append(out, rows)
	}
	return out
}

// start returns the first instruction of a row.
func (f *Func) start(r int) int {
	i, _ := f.span(r)
	return i
}

// ErrMoved means that a call can't go on in the new version as it is, but
// maybe in another compile of it.
var ErrMoved = errors.New("its variables would be in other places")

// count sorts variables by their names.
func count(vs []*variable) map[string][]*variable {
	m := map[string][]*variable{}
	for _, v := range vs {
		m[v.name] = append(m[v.name], v)
	}
	return m
}

// partners pairs the variables that both versions have at a point. A variable
// that is only in the new one has no value there, or something would have
// changed that ran before.
func (e *Edit) partners(t *Func, rows []int, p point) (map[*variable]*variable, error) {
	was := e.run.live(e.rows[p.old], e.old.around(p.old, e.rows))
	is := t.live(rows[p.new], e.new.around(p.new, rows))
	out := map[*variable]*variable{}
	olds := count(was)
	for name, vs := range count(is) {
		if len(olds[name]) > 0 && len(olds[name]) != len(vs) {
			return nil, fmt.Errorf("there is another %s now", name)
		}
		for i, v := range vs {
			if len(olds[name]) == 0 {
				if v.lost {
					return nil, errPlace
				}
				continue
			}
			o := olds[name][i]
			if !o.typ.Same(v.typ) {
				return nil, fmt.Errorf("the type of %s changed", name)
			}
			if o.lost || v.lost {
				return nil, errPlace
			}
			out[v] = o
		}
	}
	return out, nil
}

// Direct plans to go on in t, which has the frame of the running call as it
// is, only longer or shorter.
func (e *Edit) Direct(t *Func) (*Plan, error) {
	rows, err := match(e.new, t)
	if err != nil {
		return nil, err
	}
	return e.plan(t, rows, func(p point) error {
		vars, err := e.partners(t, rows, p)
		if err != nil {
			return err
		}
		for v, o := range vars {
			if v.off != o.off {
				return ErrMoved
			}
		}
		if !slices.Equal(e.run.saved, t.saved) || (e.run.guard == nil) != (t.guard == nil) || t.guard != nil && t.guarded() != e.run.guarded() {
			return ErrMoved
		}
		// What ran before the point put everything where the new version
		// would have, temporary objects included.
		for i, ran := range e.old.before(e.old.start(p.old)) {
			r := e.old.rowAt(e.old.ins[i].off)
			if !ran || e.old.setsUp(i) || i > 0 && e.old.rowAt(e.old.ins[i-1].off) == r && !e.old.setsUp(i-1) {
				continue
			}
			n := e.new.rowAt(e.new.ins[e.to[i]].off)
			if !slices.EqualFunc(e.run.slots(e.rows[r]), t.slots(rows[n]), func(a, b place) bool {
				return a.off == b.off && a.access == b.access || t.arm && a.sp && b.sp && a.raw == b.raw && a.access == write && b.access == write ||
					t.arm && a.size == b.size && a.access == b.access && a.index == b.index && t.spare(t.start(rows[p.new]), b)
			}) {
				return ErrMoved
			}
		}
		return nil
	})
}

// plan checks the points and returns those that hold.
func (e *Edit) plan(t *Func, rows []int, check func(point) error) (*Plan, error) {
	if t.wild || t.data == nil && t.special() { // the program's own code may have tables for a switch
		return nil, errUnknown
	}
	if e.run.arm && (t.hasFP != e.run.hasFP || t.fp != e.run.fp) {
		return nil, ErrMoved
	}
	out := &Plan{Target: t}
	for n, ps := range e.points {
		why, found := e.whys[n], false
		for k, p := range ps {
			j, err := e.at(t, e.rows[p.old], rows[p.new])
			if err == nil && e.Whole && !j.Whole {
				err = errors.New("a thread may be where the jump has to go")
			}
			if err == nil {
				err = check(p)
			}
			if err != nil {
				if k == 0 || errors.Is(err, ErrMoved) {
					why = err
				}
				continue
			}
			if found = !slices.ContainsFunc(out.Jumps, func(o Jump) bool { return o.At < j.At+e.size(j) && j.At < o.At+e.size(o) }); found {
				out.Jumps = append(out.Jumps, j)
				break
			}
		}
		if !found && (out.Why == nil || errors.Is(why, ErrMoved)) {
			out.Why = why
		}
	}
	switch {
	case len(out.Jumps) > 0:
		return out, nil
	case out.Why != nil:
		return nil, out.Why
	}
	return nil, errors.New("it has no loop")
}

// at checks a point in the code itself.
func (e *Edit) at(t *Func, from, to int) (Jump, error) {
	r := e.run
	i, k := r.start(from), t.start(to)
	j := Jump{At: r.rows[from].off, To: t.rows[to].off, SP: t.body}
	if r.ins[i].off != j.At || t.ins[k].off != j.To || i < r.setup || k < t.setup || j.At < e.jump {
		return j, errUnknown
	}
	if inside(r.inlined, j.At) || inside(t.inlined, j.To) {
		return j, errors.New("its loop is in another function's code")
	}
	if !r.known[i] || !t.known[k] || r.sp[i] != r.body || t.sp[k] != t.body {
		return j, errors.New("its loop is inside an expression")
	}
	if need, err := t.free(k); err != nil {
		return j, err
	} else if !need.empty() {
		return j, errors.New("a register has a value there")
	}
	// The bytes that the jump replaces.
	end := j.At + e.jump
	if j.Whole = r.ins[i].end() >= end; j.Whole {
		return j, nil
	}
	if !e.room(i, end) {
		return j, errRoom
	}
	j.Prefixes = e.prefixes(i, end)
	return j, nil
}

func (e *Edit) prefixes(i, end int) int {
	for n := range 3 {
		if e.room(i, end+n) && e.run.index(end+n-1) < 0 {
			return n
		}
	}
	for n := range 3 {
		if e.room(i, end+n) && e.run.Line(end+n-1) == "" {
			return n
		}
	}
	return 0
}

// Line returns the line that begins at an offset, or "".
func (f *Func) Line(off int) string { return f.lines[off] }

// room reports whether a jump can replace the code from an instruction to end.
func (e *Edit) room(i, end int) bool {
	f := e.run
	if end > len(f.Code) || f.wild || slices.ContainsFunc(e.Entered, func(off int) bool { return off > f.ins[i].off && off < end }) {
		return false
	}
	for n := i; n < len(f.ins) && f.ins[n].off < end; n++ {
		if n > i && f.blocks[f.of[n]].from == n || f.ins[n].end() < end && f.ins[n].flow != next {
			return false
		}
	}
	return true
}

func (e *Edit) size(j Jump) int { return e.jump + j.Prefixes }

// Reaches reports whether a call of the function that is at an offset now can
// get to one of the jumps, and whether it is certain to get there or to return,
// unless something it calls never does.
func (e *Edit) Reaches(p *Plan, at int) (can, sure bool) {
	r := e.run
	i := r.index(at)
	if n := slices.IndexFunc(r.ins, func(n ins) bool { return r.gnu && n.off < at && at < n.end() }); n >= 0 {
		i = n + 1 // it's in the middle of several that count as one
	}
	if i < 0 {
		return false, false
	}
	sure = true
	stops := map[int]bool{}
	for _, j := range p.Jumps {
		stops[r.index(j.At)] = true
	}
	const open, done = 1, 2
	state := make([]uint8, len(r.ins)+1)
	type step struct {
		i    int
		succ []int
	}
	var stack []step
	push := func(i int) {
		can = can || stops[i]
		sure = sure && state[i] != open
		if i >= len(r.ins) || stops[i] || state[i] != 0 {
			return
		}
		state[i] = open
		n := &r.ins[i]
		s := step{i: i}
		switch n.flow {
		case computed:
			for b, k := range r.blocks {
				if r.wild || slices.Contains(r.blocks[r.of[i]].succ, b) {
					s.succ = append(s.succ, k.from)
				}
			}
		case jump, branch:
			if t := r.index(n.to); t >= 0 {
				s.succ = append(s.succ, t)
			}
		}
		if n.flow == next || n.flow == call || n.flow == branch {
			s.succ = append(s.succ, i+1)
		}
		stack = append(stack, s)
	}
	push(i)
	for len(stack) > 0 {
		s := &stack[len(stack)-1]
		if len(s.succ) == 0 {
			state[s.i] = done
			stack = stack[:len(stack)-1]
			continue
		}
		n := s.succ[0]
		s.succ = s.succ[1:]
		push(n)
	}
	return can, can && sure
}
