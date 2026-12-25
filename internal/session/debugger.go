package session

// Debugger is the error for a save that a debugger is in the way of. A restart is no answer to it.
type Debugger struct{ Why string }

func (e *Debugger) Error() string { return e.Why }
