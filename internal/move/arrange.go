package move

import (
	"errors"
	"math"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mangle"
)

// maxFrame is how large a frame may get. Each time that the variables of a
// running call are arranged anew, it grows by the size of the function's frame.
const maxFrame = 128 << 10

// Arrange plans to go on in base, a compile of the new version whose frame
// can be changed: Loosen made it. The variables of the running call stay where
// they are, as something may point to them. Everything else that the new
// version needs gets a place below the frame of the call.
func (e *Edit) Arrange(base *Func) (*Plan, error) {
	rows, err := match(e.new, base)
	if err != nil || base.guard != nil {
		return nil, errCompiled
	}
	if slices.ContainsFunc(base.saved, func(s saved) bool { return s.reg != r10 && !base.linked(s) }) { // clang does so for a call with many arguments
		return nil, ErrMoved
	}
	if base.arm && !(base.links() && e.run.links()) { // it calls nothing
		return nil, ErrMoved
	}
	for i := range base.ins {
		if base.arm {
			if err := base.movable(i); err != nil {
				return nil, err
			}
			continue
		}
		if s := base.ins[i].frame; s != nil && (!s.sp || base.bySP) && i >= base.setup && s.width != 4 || base.ins[i].flow == ret && !(i > 0 && base.is(i-1, 0xc9)) {
			return nil, errFrame
		}
		if n := base.ins[i].def; !n.and(gpr(rbx).or(gpr(12)).or(gpr(13)).or(gpr(14)).or(gpr(15))).empty() {
			return nil, errChanges
		}
	}
	owners, err := e.owners(base, rows)
	if err != nil {
		return nil, err
	}
	runs := make([]bool, len(base.ins))
	for _, ps := range e.points {
		for _, p := range ps {
			for i, is := range base.after(base.start(rows[p.new])) {
				runs[i] = runs[i] || is
			}
		}
	}
	// The next edit often needs the same places as the last one.
	if e.run.moved != nil {
		if t, err := base.arrange(e.run.moved, e.run.fp, owners, runs); err == nil {
			if p, err := e.Direct(t); err == nil {
				p.Deeper = e.deeper(t)
				return p, nil
			}
		}
	}

	room := (-e.run.lowest() + 63) &^ 63
	if room-base.body > maxFrame {
		return nil, errors.New("its stack frame would get too large")
	}
	var pins []shift
	for n, ps := range e.points {
		var good []point
		for k, p := range ps {
			more, err := e.pins(base, rows, p, pins)
			if err == nil {
				pins, good = more, append(good, p)
				break
			}
			if k == 0 {
				e.whys[n] = err
			}
		}
		e.points[n] = good
	}
	end := int64(-16)
	if base.arm {
		end = 0
	}
	t, err := base.arrange(append(pins, shift{math.MinInt64, end, -room}), e.run.fp, owners, runs)
	if err != nil {
		return nil, err
	}
	plan, err := e.plan(t, rows, func(p point) error {
		if t.carries(t.start(rows[p.new]), owners) {
			return errors.New("a temporary object has to live on, and it would be in another place")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	plan.Deeper = e.deeper(t)
	for _, s := range e.run.saved {
		if s.reg == r10 || e.run.linked(s) {
			continue
		}
		plan.Back = append(plan.Back, Register(struct {
			Reg int
			Off int64
		}{s.reg, s.off}))
	}
	return plan, nil
}

var errChanges = errors.New("its assembly code changes a register that the function doesn't save here")

// linked reports whether a register that the function saved is part of the list
// of calls that x29 begins on arm64, and links whether the function adds to it.
func (f *Func) linked(s saved) bool {
	return f.arm && f.hasFP && (s == saved{x29, f.fp} || s == saved{x30, f.fp + 8})
}

func (f *Func) links() bool {
	n := 0
	for _, s := range f.saved {
		if f.linked(s) {
			n++
		}
	}
	return n == 2
}

// movable checks an instruction of a compile for Arrange on arm64.
func (f *Func) movable(i int) error {
	in := &f.ins[i]
	if i < f.setup {
		return nil
	}
	if in.odd {
		return errUnknown
	}
	if in.flow == ret { // mov sp, x16 before it, as Loosen has it
		n := i - 1
		for n > 0 && le.Uint32(f.Code[f.ins[n].off:])>>12 == 0xd5032 {
			n--
		}
		if n < 0 || le.Uint32(f.Code[f.ins[n].off:]) != 0x9100021f {
			return errFrame
		}
	}
	for r := 19; r < 29; r++ {
		if !in.def.and(gpr(r)).empty() {
			return errChanges
		}
	}
	for r := 8; r < 16; r++ {
		if !in.def.and(xmm(r)).empty() {
			return errChanges
		}
	}
	return nil
}

func (e *Edit) deeper(t *Func) Depth {
	return Depth{More: e.run.body - t.body, Anyway: max(e.old.body-e.new.body, 0), Extra: e.new.body - t.body}
}

// pins adds the variables that keep their places if the call goes on at p.
func (e *Edit) pins(base *Func, rows []int, p point, have []shift) ([]shift, error) {
	vars, err := e.partners(base, rows, p)
	if err != nil {
		return nil, err
	}
	out := slices.Clone(have)
	for v, o := range vars {
		if v.typ.Size == 0 {
			return nil, errPlace
		}
		if v.off >= 0 {
			if v.off != o.off {
				return nil, ErrMoved
			}
			continue
		}
		s := shift{v.off, v.off + v.typ.Size, o.off - v.off}
		if slices.Contains(out, s) {
			continue
		}
		if slices.ContainsFunc(out, func(h shift) bool {
			return s.from < h.to && h.from < s.to || s.from+s.by < h.to+h.by && h.from+h.by < s.to+s.by
		}) {
			return nil, ErrMoved
		}
		out = append(out, s)
	}
	return out, nil
}

// owners finds out which variable each reference to the frame belongs to, by
// instruction. There is none for temporary values, and more than one if
// hotcraft can't tell.
//
// The address alone isn't enough: the end of an array is also where the next
// variable starts, and a[i-4] may refer to a place before a. But the new
// version was compiled twice, with the variables in different places. A
// reference belongs to the variable that it has the same distance to in both.
func (e *Edit) owners(base *Func, rows []int) (map[int][]*variable, error) {
	other := map[*variable]*variable{}
	if !slices.EqualFunc(base.vars, e.new.vars, func(a, b *variable) bool {
		other[a] = b
		return a.name == b.name && a.typ.Same(b.typ)
	}) {
		return nil, errCompiled
	}
	hard := func(f *Func, r int) []int {
		var out []int
		for i, to := f.span(r); i < to; i++ {
			if _, s, ok := f.slot(i); ok && (s.access&addr != 0 || s.index) && !f.setsUp(i) && !f.ins[i].spSet && !f.reaches(i) {
				out = append(out, i)
			}
		}
		return out
	}
	out := map[int][]*variable{}
	for r, n := range rows {
		if n < 0 {
			continue
		}
		is, twin := hard(base, n), hard(e.new, r)
		if len(is) != len(twin) {
			return nil, errCompiled
		}
		for n, i := range is {
			off, s, _ := base.slot(i)
			off2, _, _ := e.new.slot(twin[n])
			var own []*variable
			for v, w := range other {
				d := off - v.off
				if v.lost || w.lost || d != off2-w.off || !s.index && (d < 0 || d > v.typ.Size) {
					continue
				}
				if s.index && (d < 0 || d >= v.typ.Size) && slices.ContainsFunc(base.vars, func(o *variable) bool { return o.holds(off) && off-o.off == off2-other[o].off }) {
					continue // it's inside of another one
				}
				own = append(own, v)
			}
			// gcc gets to the end of an array only where the array can be used, also
			// to destroy it. Elsewhere, it's what starts there.
			pc := base.ins[i].off
			if base.gcc && slices.ContainsFunc(own, func(v *variable) bool { return v.off == off && inside(v.scope, pc) }) {
				own = slices.DeleteFunc(own, func(v *variable) bool { return v.off+v.typ.Size == off && !inside(v.scope, pc) })
			}
			out[i] = own
		}
	}
	for i := range base.ins {
		if off, s, ok := base.slot(i); ok && out[i] == nil && (s.access&addr == 0 && !s.index || base.reaches(i)) {
			for _, v := range base.vars {
				if v.holds(off) {
					out[i] = []*variable{v}
				}
			}
		}
	}
	return out, nil
}

// reaches reports whether an address is only for the next instruction, which
// uses the place. gcc does that on arm64 if the place is far away.
func (f *Func) reaches(i int) bool {
	in := &f.ins[i]
	if !f.gnu || in.frame.access != addr || i+1 == len(f.ins) || f.of[i+1] != f.of[i] {
		return false
	}
	next := &f.ins[i+1]
	if next.mem == nil || in.def != gpr(next.base) || next.mem.off != 0 || next.mem.index || next.mem.access&addr != 0 {
		return false
	}
	used := false
	if next.def.and(in.def).empty() && i+2 < len(f.ins) {
		f.follow(i+2, 1, true, func(n int, old []bool) {
			used = used || old[0] && (f.ins[n].odd || !f.ins[n].use.and(in.def).empty())
			old[0] = old[0] && f.ins[n].def.and(in.def).empty()
		})
	}
	return !used
}

var errOwner = errors.New("hotcraft can't tell which variables it uses")

// arrange returns the function with other places in its frame. The first shift
// that applies counts. runs tells which instructions a moved call can get to:
// for the others, it doesn't matter which variable they use. On arm64, fp is
// where the frame pointer of the running call points.
func (f *Func) arrange(shifts []shift, fp int64, owners map[int][]*variable, runs []bool) (*Func, error) {
	by := func(off int64) (int64, bool) {
		for _, s := range shifts {
			if off >= s.from && off < s.to {
				return s.by, s.from > math.MinInt64
			}
		}
		return 0, false
	}
	for _, v := range f.vars {
		for _, s := range shifts {
			if s.from > math.MinInt64 && v.off < s.to && s.from < v.off+v.typ.Size && (v.off < s.from || v.off+v.typ.Size > s.to) {
				return nil, ErrMoved // only a part of it would move
			}
		}
	}
	below, _ := by(math.MinInt64) // where the stack pointer goes
	t := &Func{Name: f.Name, Code: slices.Clone(f.Code), rows: f.rows, lines: f.lines, refs: f.refs, pads: f.pads, inlined: f.inlined, moved: shifts, arm: f.arm, gcc: f.gcc, gnu: f.gnu}
	derived := map[int]int64{} // where accesses through another register should go
	for i := range f.ins {
		off, s, ok := f.slot(i)
		if f.arm && i >= f.setup && !ok && f.ins[i].frame != nil && runs[i] {
			return nil, errFrame
		}
		if ok && f.ins[i].loose && (f.setsUp(i) || off >= f.fp && off < f.fp+16) { // the list of calls, or the caller's frame
			if off != 0 {
				off += fp - f.fp
			}
			if err := t.stretch(f.ins[i].off, off-f.sp[i]-below); err != nil {
				return nil, err
			}
			continue
		}
		if !ok || f.setsUp(i) {
			continue
		}
		d, pinned := by(off)
		for n, v := range owners[i] {
			was := d
			if d, pinned = by(v.off); n > 0 && d != was && runs[i] {
				return nil, errOwner
			}
		}
		if len(owners[i]) == 0 && pinned && runs[i] {
			return nil, errOwner
		}
		if f.arm {
			switch at := off + d; {
			case f.ins[i].mem != nil:
				derived[i] = at
			case f.ins[i].loose:
				if err := t.stretch(f.ins[i].off, at-f.sp[i]-below); err != nil {
					return nil, err
				}
			case s.sp && d != below, !s.sp && at-fp != s.off:
				if runs[i] {
					return nil, errFrame
				}
			}
			continue
		}
		if s.sp {
			d -= below
		}
		le.PutUint32(t.Code[f.ins[i].off+s.at:], uint32(int32(s.off+d)))
	}
	if err := t.analyse(); err != nil {
		return nil, err
	}
	for _, v := range f.vars {
		w := *v
		d, _ := by(v.off)
		w.off += d
		t.vars = append(t.vars, &w)
	}
	t.body += below
	for i := range t.sp {
		t.sp[i] += below
	}
	if !f.arm {
		return t, nil
	}
	for i := range t.saved {
		t.saved[i].off += fp - f.fp
	}
	t.fp = fp
	t.bases()
	for i, at := range derived {
		if off, _, ok := t.slot(i); runs[i] && (!ok || off != at) {
			return nil, errOwner
		}
	}
	return t, nil
}

// cell is a place for a temporary value.
type cell struct {
	from, to int64
	limit    int64 // where the next variable starts
}

func (c cell) meets(o cell) bool { return c.from < o.to && o.from < c.to }

// carries reports whether a temporary value may be set before instruction at
// and used after it. The new version would look for it where the old one never
// put it.
func (f *Func) carries(at int, owners map[int][]*variable) bool {
	cells := make([]*cell, len(f.ins))
	starts := []int64{0}
	for _, v := range f.vars {
		starts = append(starts, v.off)
	}
	for i := range f.ins {
		if off, _, ok := f.slot(i); ok && off < 0 && len(owners[i]) == 0 && !f.setsUp(i) {
			cells[i] = &cell{from: off}
		}
	}
	above := func(off int64) int64 {
		end := int64(0)
		for _, s := range starts {
			if s > off {
				end = min(end, s)
			}
		}
		return end
	}
	for _, c := range cells {
		if c != nil {
			c.limit = above(c.from)
		}
	}
	for _, c := range cells {
		if c != nil {
			starts = append(starts, c.from)
		}
	}
	// plain is an access of a known size, not of an address.
	plain := func(i int) bool {
		s := f.ins[i].frame
		return s.access&addr == 0 && !s.index && s.size > 0
	}
	for i, c := range cells {
		if c == nil {
		} else if plain(i) {
			c.to = c.from + f.ins[i].frame.size
		} else {
			c.to = above(c.from)
		}
	}
	writes := func(i int, c cell) bool {
		return plain(i) && f.ins[i].frame.access == write && cells[i].from <= c.from && cells[i].to >= c.to
	}

	var early []cell
	before := f.before(at)
	for i, ran := range before {
		if ran && cells[i] != nil && !slices.Contains(early, *cells[i]) {
			early = append(early, *cells[i])
		}
	}
	// The first use of a place after the function began gives it a value. If
	// the code gets there again, it does so again.
	first := make([]bool, len(f.ins))
	f.follow(0, len(early), false, func(i int, open []bool) {
		if cells[i] == nil {
			return
		}
		first[i] = before[i] && (!plain(i) || f.ins[i].frame.access&read == 0)
		for n, c := range early {
			if c.meets(*cells[i]) {
				first[i] = first[i] && open[n]
				open[n] = false
			}
		}
	})
	used := false
	f.follow(at, len(early), true, func(i int, old []bool) {
		if cells[i] == nil {
			return
		}
		for n, c := range early {
			if !old[n] || !c.meets(*cells[i]) {
				continue
			}
			used = used || !first[i] && !writes(i, c)
			old[n] = false
		}
	})
	if used {
		return true
	}

	// Whatever is read there has to be set there, or passed by its address.
	var reads []cell
	for i, c := range cells {
		if c != nil && plain(i) && f.ins[i].frame.access&read != 0 && !slices.Contains(reads, *c) {
			reads = append(reads, *c)
		}
	}
	f.follow(at, len(reads), true, func(i int, unset []bool) {
		if cells[i] == nil {
			return
		}
		for n, c := range reads {
			if !unset[n] {
				continue
			}
			if plain(i) && f.ins[i].frame.access&read != 0 && c == *cells[i] {
				used = true
			}
			if writes(i, c) || !plain(i) && cells[i].from <= c.from && c.from < cells[i].limit {
				unset[n] = false
			}
		}
	})
	return used
}

// follow visits what may run from an instruction on, with n facts that are
// true at the start. Visit changes them. A fact is false after code that can be
// reached in several ways only if it's false on all of them. throws tells
// whether to follow exceptions.
func (f *Func) follow(at, n int, throws bool, visit func(i int, facts []bool)) {
	state := make([][]bool, len(f.blocks))
	type step struct {
		block, from int
		facts       []bool
	}
	todo := []step{{f.of[at], at, slices.Repeat([]bool{true}, n)}}
	for len(todo) > 0 {
		s := todo[0]
		todo = todo[1:]
		facts, calls := slices.Clone(s.facts), make([]bool, n)
		for i := s.from; i < f.blocks[s.block].to; i++ {
			visit(i, facts)
			if f.ins[i].calls() {
				for k := range facts {
					calls[k] = calls[k] || facts[k]
				}
			}
		}
		for _, b := range f.blocks[s.block].succ {
			out := facts
			if !throws && (b == f.anywhere() || b == f.blocks[s.block].pad) {
				continue
			}
			if b == f.anywhere() {
				out = calls
			}
			more := state[b] == nil
			if more {
				state[b] = make([]bool, n)
			}
			for k, is := range out {
				if is && !state[b][k] {
					state[b][k], more = true, true
				}
			}
			if more {
				todo = append(todo, step{b, f.blocks[b].from, state[b]})
			}
		}
	}
}

// Loosen changes the assembly of a function, by its symbol, so that Arrange
// can change its frame: every offset gets 4 bytes, and the end of the function
// doesn't count on the size of the frame.
func Loosen(asm, name string) string {
	if strings.Contains(asm, ", %function") {
		return loosenArm64(asm, name)
	}
	var out strings.Builder
	inside := false
	held := "" // a line that may have to change with the next one
	for l := range strings.Lines(asm) {
		s, _, _ := strings.Cut(l, "#")
		s = strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(mangle.Plain(l), name+":"):
			inside = true
		case inside && strings.HasPrefix(s, ".size") && strings.Contains(mangle.Plain(s), name):
			inside = false
		case inside && held != "" && strings.HasPrefix(s, "popq\t%rbp"):
			out.WriteString("\tleave\n")
			held = ""
			continue
		}
		out.WriteString(held)
		held = ""
		if inside && strings.HasPrefix(s, "addq\t$") && strings.HasSuffix(s, "%rsp") {
			held = l
			continue
		}
		if inside && (strings.Contains(s, "(%rbp") || strings.Contains(s, "(%rsp")) && !strings.HasPrefix(s, ".") {
			l = "\t{disp32} " + s + "\n"
		} else if r, ok := strings.CutPrefix(s, "movq\t%rsp, "); ok && inside && r != "%rbp" {
			l = "\t{disp32} leaq\t0(%rsp), " + r + "\n"
		}
		out.WriteString(l)
	}
	out.WriteString(held)
	return out.String()
}
