package pause

import (
	"errors"
	"io"
	"syscall"
	"time"
)

// Registers are those of one call, by their DWARF number. The last one is the
// program counter.
type Registers [registerCount]uint64

func NewRegisters(t *syscall.PtraceRegs) (r Registers) {
	f := registers(t)
	copy(r[:], f.reg[:])
	r[len(r)-1] = f.pc
	return r
}

var (
	ErrHandler = errors.New("it is in a signal handler")
	ErrLost    = errors.New("its calls can't be followed")
)

// AfterHandler reports whether the call is the kernel's code that comes after a signal
// handler. On arm64, no table says so.
func (r *Registers) AfterHandler(mem io.ReaderAt) bool {
	f := frame{pc: r[len(r)-1]}
	copy(f.reg[:], r[:])
	_, is := beforeSignal(&f, mem)
	return is
}

// Caller goes on to the function that called the one at pc. table is where the
// search table of its module is. It returns false if there is none. Unlike
// others here it takes no guesses, for a thread that is to be borrowed. After until
// it returns ErrLong. inner is set for the call that the thread is in.
func (r *Registers) Caller(mem io.ReaderAt, table, pc uint64, inner bool, until time.Time) (bool, error) {
	u := &unwinder{mem: mem, until: until}
	record, err := u.search(table, pc)
	if err != nil {
		return false, ErrLost
	}
	f := frame{pc: r[len(r)-1]}
	copy(f.reg[:], r[:])
	up, ok, err := u.step(&f, pc, record)
	switch {
	case err == ErrLong:
		return false, err
	case up.inner:
		return false, ErrHandler
	case err != nil:
		return false, ErrLost
	case up.back == undefined:
		return false, nil
	case inner && up.back == same && up.reg[stackReg] == f.reg[stackReg]: // on arm64 it may keep nothing on the stack
	case up.back != saved && up.back != savedAt || up.reg[stackReg] <= f.reg[stackReg]:
		return false, ErrLost
	}
	copy(r[:], up.reg[:])
	r[len(r)-1] = up.pc
	return ok, nil
}
