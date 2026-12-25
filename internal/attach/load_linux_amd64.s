#include "textflag.h"

// The program's new thread runs this. hotcraft copies the bytes there, so they
// may only use the addresses in DI, a struct loader.
TEXT ·loader(SB), NOSPLIT|NOFRAME, $0-0
	SUBQ	$8, SP
	MOVQ	BX, 0(SP)
	MOVQ	DI, BX
	MOVQ	0(BX), DI
	MOVL	$2, SI // RTLD_NOW
	MOVQ	24(BX), AX
	CALL	AX // dlopen
	TESTQ	AX, AX
	JEQ	failed
	MOVQ	AX, DI
	MOVQ	8(BX), SI
	MOVQ	32(BX), AX
	CALL	AX // dlsym
	TESTQ	AX, AX
	JEQ	failed
	LEAQ	64(BX), DI
	MOVQ	0(SP), BX
	ADDQ	$8, SP
	JMP	AX // hotcraft_attach, which frees this memory
failed:
	MOVQ	40(BX), AX
	CALL	AX // dlerror
	MOVQ	AX, DX
	MOVLQSX	64(BX), DI
	MOVQ	16(BX), SI
	XORL	AX, AX
	MOVQ	48(BX), CX
	CALL	CX // dprintf
	MOVLQSX	68(BX), DI
	MOVQ	56(BX), AX
	CALL	AX // close
	MOVLQSX	64(BX), DI
	MOVQ	56(BX), AX
	CALL	AX
	XORL	AX, AX
	MOVQ	0(SP), BX
	ADDQ	$8, SP
	RET

// func address() unsafe.Pointer
TEXT ·address(SB), NOSPLIT, $0-8
	LEAQ	·loader(SB), AX
	MOVQ	AX, ret+0(FP)
	RET
