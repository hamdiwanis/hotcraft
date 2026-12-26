package agent

// Requests to the agent, as in agent.c.
const (
	opDlsym     = 2
	opWrite     = 3
	opEhreg     = 4
	opCommit    = 5
	opRead      = 6
	opPrepare   = 7
	opApply     = 8
	opThread    = 9
	opStacks    = 10
	opHold      = 11
	opCall      = 12
	opRelease   = 13
	opAvoid     = 14
	opTls       = 15
	opResume    = 20
	opSettle    = 21
	opCrashed   = 22
	opMark      = 30
	opThaw      = 35
	opOriginal  = 40
	opPointers  = 41
	opThreads   = 42
	opBegin     = 50
	opSpare     = 51
	opStill     = 52
	opBegun     = 53
	opImages    = 60
	opDlsymIn   = 61
	opPool      = 62
	opHoldLoads = 63
	opGo        = 64
	opKeep      = 65
	opClaim     = 66
	opDebug     = 70
	opForget    = 71
	opExpect    = 72
	opSignal    = 73
	opMap       = 74
	opFile      = 80
)

// What the agent says that hcc looks for.
const (
	NoRoom   = "no free memory near the program"
	partly   = "and only some functions have their new code"
	unloaded = "a library was closed"
	inUse    = "in use: "

	forbidden = "the program doesn't allow new code in its memory"
	taken     = "the program uses the memory that new code should get"
	seccomp   = "a thread of the program restricts its own system calls (seccomp) and could be killed by a signal"
)
