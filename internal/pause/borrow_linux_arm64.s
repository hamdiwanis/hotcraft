#include "textflag.h"

// func borrowed()
// This runs in the other program: hotcraft copies the bytes there. The borrowed
// thread calls R19. At the first system call after that, hotcraft takes the
// thread back. If hotcraft was killed, the thread goes on and restores itself
// from R21, a struct way. That is on its own stack, so signals may arrive.
TEXT ·borrowed(SB), NOSPLIT|NOFRAME, $0-0
	CALL	(R19)
	MOVD	R0, R20
	MOVD	$178, R8 // gettid
	SVC
	MOVD	R21, RSP
	MOVD	$139, R8 // rt_sigreturn
	SVC

// func address() unsafe.Pointer
TEXT ·address(SB), NOSPLIT, $0-8
	MOVD	$·borrowed(SB), R0
	MOVD	R0, ret+0(FP)
	RET
