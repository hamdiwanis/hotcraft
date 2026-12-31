package pause

import (
	"errors"
	"io"
	"time"
)

// Registers are those of one call, by their DWARF number. The last one is the
// program counter.
type Registers [registerCount]uint64

var (
	ErrHandler = errors.New("it is in a signal handler")
	ErrLost    = errors.New("its calls can't be followed")
)

// Caller goes on to the function that called the one at pc. table is where the
// search table of its module is. It returns false if there is none. Unlike
// others here it takes no guesses, for a thread that is to be borrowed. After until
// it returns ErrLong.
func (r *Registers) Caller(mem io.ReaderAt, table, pc uint64, until time.Time) (bool, error) {
	u := &unwinder{mem: mem, until: until}
	record, err := u.search(table, pc)
	if err != nil {
		return false, ErrLost
	}
	f := frame{pc: r[pcReg]}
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
	case up.back != saved || up.reg[stackReg] <= f.reg[stackReg]:
		return false, ErrLost
	}
	copy(r[:], up.reg[:])
	return ok, nil
}
