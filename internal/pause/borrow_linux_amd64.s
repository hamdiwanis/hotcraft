#include "textflag.h"

// func borrowed()
// This runs in the other program: hotcraft copies the bytes there. The borrowed
// thread calls BX. At the first system call after that, hotcraft takes the
// thread back. If hotcraft was killed, the thread goes on and restores itself
// from R13, a struct way. That is on its own stack, so signals may arrive.
TEXT ·borrowed(SB), NOSPLIT|NOFRAME, $0-0
	CALL	BX
	MOVQ	AX, R12
	MOVL	$186, AX // gettid
	SYSCALL
	MOVQ	R13, SP
	MOVL	$14, AX // rt_sigprocmask
	MOVL	$2, DI
	LEAQ	216(SP), SI
	XORL	DX, DX
	MOVL	$8, R10
	SYSCALL
	MOVQ	224(SP), CX
	TESTQ	CX, CX
	JEQ	same
	MOVL	$-1, AX
	MOVL	$-1, DX
	XRSTOR64	(CX)
same:
	POPQ	R15
	POPQ	R14
	POPQ	R13
	POPQ	R12
	POPQ	BP
	POPQ	BX
	POPQ	R11
	POPQ	R10
	POPQ	R9
	POPQ	R8
	POPQ	AX
	POPQ	CX
	POPQ	DX
	POPQ	SI
	POPQ	DI
	ADDQ	$112, SP
	POPFQ
	BYTE	$0xc2; BYTE $0x80; BYTE $0x00 // RET $128, over the red zone

// func address() unsafe.Pointer
TEXT ·address(SB), NOSPLIT, $0-8
	LEAQ	·borrowed(SB), AX
	MOVQ	AX, ret+0(FP)
	RET
