package agent

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// Forks are the processes that a program made with fork, and those that they
// made. Each has the program's memory as it was then, patches included, and a
// connection of its own. It gets every change that was made to the program
// since, in the same order.
type Forks struct {
	program *Conn
	signals bool // pause them with signals

	mu     sync.Mutex
	log    []change
	first  int // the number of the first change in it
	all    map[*fork]bool
	met    bool // there was one
	frames []pause.Frame
	unwind []unwind
	closed bool
	fits   func(Loaded) error // of the last change that isn't in the log anymore
	old    func(Loaded) error
	checks int // how often that was set
	told   func(pid int, why error, mixed bool)
}

// change is a request that changed the program's memory.
type change struct {
	op   uint32
	body []byte
	at   time.Time

	fresh  bool  // it tells all unwinders about new code
	code   *Code // of a redirect
	jump   uint64
	empty  []pause.Code
	images []Loaded // that the program had then
}

type fork struct {
	*Conn
	has    int // changes
	err    error
	silent bool // it kept Settle waiting
	got    int  // the last change that made it run other code
	wake   chan struct{}
	asks   []func()
	fits   func(Loaded) error // of the last change that it has
	look   bool               // at its libraries
	loaded uint32             // what Go gets then, if a thread waits
	mixed  bool               // it runs old code of one with new code of the program
	checks int                // the last one of Forks that it had
	named  map[string]bool
}

// Behind is a process that runs old code.
type Behind struct {
	PID int
	Why string
}

// Follow gets ready for the forks of a program that has just connected.
func (a *Conn) Follow(signals bool) *Forks {
	a.Forks = &Forks{program: a, signals: signals, all: map[*fork]bool{}}
	a.family = a.Forks
	return a.Forks
}

func (f *Forks) add(c change) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if c.at = time.Now(); c.code != nil {
		c.images = f.program.images
	}
	if c.fresh {
		f.unwind = append(f.unwind, unwind{f.first + len(f.log), c.body[:24]})
	}
	f.log = append(f.log, c)
	for k := range f.all {
		k.rouse()
	}
	if len(f.all) == 0 { // a new fork connects at once
		n := slices.IndexFunc(f.log, func(o change) bool { return c.at.Sub(o.at) <= 2*patience })
		if n > 0 {
			f.drop(n)
		}
	}
}

// taken returns the memory near a range that forks use: they need the program's new
// memory at the same address.
func (f *Forks) taken(from, to uint64) (out [][2]uint64) {
	const far = 1 << 31
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.all {
		b, _ := os.ReadFile(pause.Proc(int(k.PID), "maps"))
		last := -1
		for l := range strings.Lines(string(b)) {
			var r [2]uint64
			if _, err := fmt.Sscanf(l, "%x-%x", &r[0], &r[1]); err != nil || r[1]+far < from || r[0] > to+far {
				continue
			}
			if last >= 0 && out[last][1] == r[0] {
				out[last][1] = r[1]
				continue
			}
			last, out = len(out), append(out, r)
		}
	}
	return out
}

// drop forgets the first changes. The lock is held.
func (f *Forks) drop(n int) {
	f.fits = fits(f.fits, f.log[:n])
	f.first, f.log = f.first+n, slices.Clone(f.log[n:])
}

func fits(was func(Loaded) error, log []change) func(Loaded) error {
	for _, c := range log {
		if c.code != nil && c.code.Fits != nil {
			was = c.code.Fits
		}
	}
	return was
}

// Tell names a function that is told about each fork that has loaded a library
// with old code itself. mixed means that the library doesn't go together with
// the program's new code. The fork waits until the function returns.
func (f *Forks) Tell(told func(pid int, why error, mixed bool)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.told = told
}

// Check has the libraries that forks load themselves looked at, from now on and
// those that they have. old returns an error for one with old code.
func (f *Forks) Check(old func(Loaded) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.old = old
	f.checks++
	for k := range f.all {
		k.rouse()
	}
}

// AnyMixed reports whether there is such a fork.
func (f *Forks) AnyMixed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.all {
		if k.mixed {
			return true
		}
	}
	return false
}

// begin starts over for a program that has forked nothing yet.
func (f *Forks) begin() {
	if f != nil {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.fits, f.log, f.first = fits(f.fits, f.log), nil, 0
		for i := range f.unwind {
			f.unwind[i].by = -1
		}
	}
}

// Fit says what goes together with the code that a program starts with.
func (f *Forks) Fit(fits func(Loaded) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fits = fits
}

// Own notes that something was done to the program or to the library at an
// address that its forks can't repeat.
func (a *Conn) Own(at uint64, why string) error {
	if _, err := a.request(opWrite, le.AppendUint64(le.AppendUint64(nil, a.FirstPool), 0)); err != nil {
		return err
	}
	a.Forks.add(change{code: &Code{Jumps: [][2]uint64{{at}}, Uses: map[uint64][]uint64{at: {at}}, Alone: why}})
	return nil
}

// None reports whether the program has never forked, as far as hcc knows. A fork
// that was made before now and comes later isn't patched any more then.
func (f *Forks) None() bool {
	if f.program.Write(f.program.FirstPool, nil, false) != nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.met {
		f.drop(len(f.log))
	}
	return !f.met
}

// Learn tells where the unwind records of new code are.
func (f *Forks) Learn(frames []pause.Frame) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frames = append(f.frames, frames...)
}

func (k *fork) rouse() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

// Serve patches a fork until it ends. pid is its process id as hcc sees it.
func (f *Forks) Serve(c *net.UnixConn, h *Hello, pid int) {
	defer c.Close()
	c.SetDeadline(time.Time{})
	k := &fork{Conn: listen(c, false), has: int(h.Changes), wake: make(chan struct{}, 1), named: map[string]bool{}}
	k.family = f
	if k.Hello = *h; pid != int(k.PID) {
		k.err = errors.New("it is in a PID namespace of its own")
		k.PID = uint64(pid)
	}
	k.filters = f.program.filters
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	if k.has < f.first && k.err == nil {
		k.err = errors.New("it was slow to connect to hcc, which can't tell any more what it lacks")
	}
	k.got = k.has - 1 // whatever came before the fork
	k.fits = fits(f.fits, f.log[:min(max(k.has-f.first, 0), len(f.log))])
	k.look, k.checks = h.NewestImage != h.LastImage, f.checks // one that made it may have loaded some
	f.all[k], f.met = true, true
	f.mu.Unlock()
	go k.untilAlone()
	defer func() {
		f.mu.Lock()
		delete(f.all, k)
		f.mu.Unlock()
		for _, ask := range k.asks {
			ask()
		}
	}()
	for {
		f.mu.Lock()
		var next *change
		asks := k.asks
		k.asks = nil
		if k.err == nil && k.has < f.first+len(f.log) {
			next = &f.log[k.has-f.first]
		}
		k.look = k.look || k.checks != f.checks
		f.mu.Unlock()
		for _, ask := range asks {
			ask()
		}
		switch {
		case next != nil:
			got, err := f.repeat(k, next)
			if err != nil && k.gone(time.After(100*time.Millisecond)) {
				return
			}
			f.mu.Lock()
			if got {
				k.got = k.has
				k.fits = fits(k.fits, []change{*next})
			}
			if k.err, k.silent = err, false; err == nil {
				k.has++
			}
			f.mu.Unlock()
		case k.look:
			f.compare(k)
		case len(asks) == 0 && k.gone(nil):
			return
		}
	}
}

// compare looks at the libraries that a fork loaded itself.
func (f *Forks) compare(k *fork) {
	f.mu.Lock()
	old, told := f.old, f.told
	k.look, k.checks = false, f.checks
	f.mu.Unlock()
	defer func() {
		if k.loaded != 0 {
			k.Go(k.loaded)
			k.loaded = 0
		}
	}()
	known := f.unwinds(k.has)
	if (k.mixed || k.fits == nil && old == nil) && len(known) == 0 {
		return
	}
	k.Claim()
	if _, err := k.Images(); err != nil {
		return
	}
	if err := k.meet(known, k.LastImage, false); err != nil && !k.gone(time.After(100*time.Millisecond)) {
		f.mu.Lock()
		k.err = cmp.Or(k.err, err)
		f.mu.Unlock()
	}
	if k.mixed || k.fits == nil && old == nil {
		return
	}
	own := slices.DeleteFunc(slices.Clone(k.images), func(l Loaded) bool { return l.ID <= k.LastImage })
	find := func(is func(Loaded) error) error {
		for _, l := range own {
			if err := is(l); err != nil {
				return err
			}
		}
		return nil
	}
	var err error
	if k.fits != nil {
		err = find(k.fits)
	}
	if err != nil {
		f.mu.Lock()
		k.err, k.mixed = cmp.Or(k.err, err), true
		f.mu.Unlock()
	} else if old != nil && k.err == nil {
		err = find(old)
	}
	if err != nil && told != nil && !k.named[err.Error()] {
		k.named[err.Error()] = true
		told(int(k.PID), err, k.mixed)
	}
}

// gone waits until the connection ends. It returns false if there is something
// to do, or after the time.
func (k *fork) gone(late <-chan time.Time) bool {
	wake, loads := k.wake, k.loads
	if late != nil {
		wake, loads = nil, nil
	}
	select {
	case <-k.replies:
		return true
	case k.loaded = <-loads:
		k.look = true
	case <-wake:
	case <-late:
	}
	return false
}

// repeat makes a change that the program got. It reports whether the fork runs
// other code now. It doesn't if it has none of the libraries that this is about.
func (f *Forks) repeat(k *fork, c *change) (got bool, err error) {
	if c.op == opEhreg {
		return false, k.repeatUnwind(c)
	} else if c.code == nil {
		_, err := k.request(c.op, c.body)
		return false, err
	}
	for try := 0; ; try++ {
		if _, err := k.Images(); err != nil {
			return false, err
		}
		code, err := k.fitting(c)
		if err != nil {
			return false, err
		}
		if len(code.Jumps)+len(code.Back) == 0 { // but its own forks have to know how far it is
			return false, k.Write(k.FirstPool, nil, false)
		}
		if code.Alone != "" {
			return false, errors.New(code.Alone)
		} else if c.code.Looked != nil {
			if why, ok := c.code.Looked[k.Conn]; !ok {
				return false, errors.New("hcc can't tell what it points to")
			} else if why != "" {
				return false, errors.New(why)
			}
		}
		for _, l := range k.images {
			if l.ID > k.LastImage && c.code.Fits != nil {
				if err := c.code.Fits(l); err != nil {
					return false, err
				}
			}
		}
		var why string
		if p := f.pauser(k.Conn); p == nil {
			_, err = k.Redirect(code, c.jump, nil, &why, nil, c.empty...)
		} else {
			_, err = k.Redirect(code, c.jump, only{p}, &why, nil, c.empty...)
			p.Close()
		}
		if !errors.Is(err, ErrClosed) || try == 5 {
			return err == nil, err
		}
		time.Sleep(time.Millisecond << (2 * try))
	}
}

// only is a Pauser without a substitute. The code was made for this way.
type only struct{ pause.Pauser }

func (p only) Do(busy pause.Busy, f func() error) (time.Duration, error) {
	d, err := p.Pauser.Do(busy, f)
	if errors.Is(err, pause.ErrUnavailable) {
		err = errors.New("hcc may not stop its threads. A debugger may be attached to it")
	}
	return d, err
}

// fitting returns what the fork needs of a redirect: only libraries from before
// the fork are the same in both. It fails if the fork has another copy of one,
// or lacks what the new code uses.
func (k *fork) fitting(c *change) (Code, error) {
	out := Code{Alone: c.code.Alone}
	for _, l := range []struct {
		to   *[][2]uint64
		from [][2]uint64
	}{{&out.Jumps, c.code.Jumps}, {&out.Back, c.code.Back}, {&out.Was, c.code.Was}} {
		var err error
		if *l.to, err = k.matching(c, l.from); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (k *fork) matching(c *change, pairs [][2]uint64) (out [][2]uint64, err error) {
	same := func(l Loaded) bool {
		return l.ID != 0 && l.ID <= k.LastImage && slices.ContainsFunc(k.images, func(o Loaded) bool { return o.ID == l.ID })
	}
next:
	for _, p := range pairs {
		uses := c.code.Uses[p[0]]
		if uses == nil {
			return nil, errors.New("hcc doesn't know what the new code uses")
		}
		for i, at := range uses {
			l := imageAt(c.images, at)
			switch own := func(o Loaded) bool { return o.Path == l.Path }; {
			case same(l):
			case i > 0 && l.Path == "":
				return nil, errors.New("it may lack a library that the new code uses")
			case i > 0:
				return nil, fmt.Errorf("it lacks %s, which the new code uses", filepath.Base(l.Path))
			case slices.ContainsFunc(k.images, own):
				return nil, fmt.Errorf("it has a %s of its own", filepath.Base(l.Path))
			default:
				continue next
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// imageAt returns the program or library at an address, or an empty one. On
// macOS, the system's libraries lie between each other's parts.
func imageAt(images []Loaded, at uint64) (out Loaded) {
	for _, l := range images {
		if at >= l.From && at < l.To && (out.ID == 0 || l.To-l.From < out.To-out.From) {
			out = l
		}
	}
	return out
}

func (f *Forks) pauser(k *Conn) pause.Pauser {
	if f.signals {
		return nil
	}
	tid, err := k.Thread()
	if err != nil {
		return nil
	}
	p := pause.New(int(k.PID), tid)
	if p != nil {
		f.mu.Lock()
		p.Learn(slices.Clone(f.frames))
		f.mu.Unlock()
	}
	return p
}

// Threads is Conn.Threads for a fork, while Each does something with it.
func (f *Forks) Threads(c *Conn) ([]pause.Thread, error) {
	if p := f.pauser(c); p != nil {
		defer p.Close()
		if out, err := p.Threads(); !errors.Is(err, pause.ErrUnavailable) {
			return out, err
		}
	}
	return c.Threads()
}

// Count returns how many changes the program has got so far.
func (f *Forks) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.first + len(f.log)
}

// Settle waits until every fork has the program's latest changes. It returns
// how many run other code since a count, and those that don't get the changes.
func (f *Forks) Settle(since int) (n int, behind []Behind) {
	for end := time.Now().Add(patience); ; time.Sleep(200 * time.Microsecond) {
		n, behind = 0, nil
		waiting, late := false, time.Now().After(end)
		f.mu.Lock()
		all := f.first + len(f.log)
		for k := range f.all {
			switch {
			case k.err != nil:
				behind = append(behind, Behind{int(k.PID), k.err.Error()})
			case k.has < all:
				waiting = waiting || !k.silent
				behind = append(behind, Behind{int(k.PID), "it doesn't answer"})
			case k.has > all:
				behind = append(behind, Behind{int(k.PID), "hcc doesn't know which patches it has"})
			case k.got >= since:
				n++
			}
			k.silent = k.silent || k.has < all && late
		}
		f.mu.Unlock()
		if !waiting || late {
			slices.SortFunc(behind, func(a, b Behind) int { return a.PID - b.PID })
			return n, behind
		}
	}
}

// PIDs lists the forks that are connected.
func (f *Forks) PIDs() map[int]bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[int]bool{}
	for k := range f.all {
		out[int(k.PID)] = true
	}
	return out
}

// Each calls do for every fork that answers, and waits. It may lack the latest
// changes. It returns those that don't answer.
func (f *Forks) Each(do func(c *Conn)) (silent []int) {
	asked, answers := map[*fork]bool{}, make(chan *fork)
	over := make(chan struct{})
	defer close(over)
	f.mu.Lock()
	for k := range f.all {
		if k.silent {
			silent = append(silent, int(k.PID))
		}
		if k.err != nil || k.silent {
			continue
		}
		asked[k] = true
		k.asks = append(k.asks, sync.OnceFunc(func() {
			do(k.Conn)
			select {
			case answers <- k:
			case <-over:
			}
		}))
		k.rouse()
	}
	f.mu.Unlock()
	for late := time.After(time.Second); len(asked) > 0; {
		select {
		case k := <-answers:
			delete(asked, k)
		case <-late:
			f.mu.Lock()
			defer f.mu.Unlock()
			for k := range asked {
				k.silent = true
				silent = append(silent, int(k.PID))
			}
			return silent
		}
	}
	return silent
}

// Stacks returns where the threads of all forks are. See Conn.Stacks.
func (f *Forks) Stacks(own [][2]uint64, learnt []pause.Frame) (out []pause.Stack) {
	var mu sync.Mutex
	silent := f.Each(func(c *Conn) {
		var at []pause.Stack
		var err error
		if p := f.pauser(c); p != nil {
			at, err = p.Stacks(own)
			p.Close()
		} else {
			at, err = c.Stacks(own, learnt)
		}
		if err != nil && !errors.Is(err, ErrGone) && !pause.Ended(int(c.PID)) {
			at = append(at, pause.Stack{Cut: true, Lost: true})
		}
		mu.Lock()
		defer mu.Unlock()
		for _, t := range at {
			t.Fork = true
			out = append(out, t)
		}
	})
	mu.Lock()
	defer mu.Unlock()
	out = slices.Clone(out)
	for _, pid := range silent {
		if !pause.Ended(pid) {
			out = append(out, pause.Stack{PID: pid, Cut: true, Lost: true, Silent: true, Fork: true})
		}
	}
	return out
}

// Close ends all connections. The processes go on with the code they have.
func (f *Forks) Close() {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	for k := range f.all {
		k.c.Close()
	}
}
