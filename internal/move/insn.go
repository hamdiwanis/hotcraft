// Package move finds out how a function that is running can go on in its new
// version, in the middle of a loop. It looks at the machine code of both and
// at their debug information, and it refuses whenever the new code wouldn't
// find in the old call's frame exactly what its own start would have put
// there. It works for -O0 code.
package move

type flow uint8

const (
	next   flow = iota
	jump        // to a known place
	branch      // there, or to the next instruction
	call
	ret      // leaves the function
	computed // a jump through a register or memory
	stop     // never goes on
)

// regs is a set of registers: general ones, and the ones for floating point.
type regs struct{ g, v uint64 }

func (r regs) and(o regs) regs   { return regs{r.g & o.g, r.v & o.v} }
func (r regs) or(o regs) regs    { return regs{r.g | o.g, r.v | o.v} }
func (r regs) minus(o regs) regs { return regs{r.g &^ o.g, r.v &^ o.v} }
func (r regs) empty() bool       { return r.g|r.v == 0 }

const flags = 1 << 62 // in regs.g

type access uint8

const (
	read  access = 1
	write access = 2
	addr  access = 4 // only the address is taken
)

// slot is a reference to the frame.
type slot struct {
	sp     bool  // relative to the stack pointer, not the frame pointer
	off    int64 // from that register
	at     int   // where the offset is in the instruction
	width  int   // of the offset there, in bytes
	size   int64 // of the access, 0 if unknown
	access access
	index  bool // a register is added
}

type ins struct {
	off, n int
	flow   flow
	to     int // where a jump or branch goes, from the function's start
	frame  *slot
	mem    *slot // on arm64, the same from another register, which is base
	base   int
	use    regs
	def    regs
	key    string // what the instruction does, without its frame offset and its target
	throws bool   // stops, but may throw an exception
	odd    bool   // hotcraft doesn't know what it does

	guard bool // it reads the stack protector's value
	loose bool // on arm64, its first two instructions have room for any offset

	push  int // register that is pushed, plus 1
	sp    int64
	spSet bool // the stack pointer gets a value that isn't known here
	spGet bool // it needs the stack pointer in another way than for an address
}

func (in ins) calls() bool { return in.flow == call || in.throws }

// final means that the code doesn't go on after it.
func (in ins) final() bool { return in.flow == ret || in.flow == computed || in.flow == stop }

func (i *ins) end() int { return i.off + i.n }
