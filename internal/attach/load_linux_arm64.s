#include "textflag.h"

// The program's new thread runs this. hotcraft copies the bytes there, so they
// may only use the addresses in R0, a struct loader.
TEXT ·loader(SB), NOSPLIT|NOFRAME, $0-0
	SUB	$32, RSP
	STP	(R29, R30), 0(RSP)
	MOVD	R19, 16(RSP)
	MOVD	RSP, R29
	MOVD	R0, R19
	MOVD	0(R19), R0
	MOVD	$2, R1 // RTLD_NOW
	MOVD	24(R19), R2
	CALL	(R2) // dlopen
	CBZ	R0, failed
	MOVD	8(R19), R1
	MOVD	32(R19), R2
	CALL	(R2) // dlsym
	CBZ	R0, failed
	MOVD	R0, R16
	ADD	$64, R19, R0
	MOVD	16(RSP), R19
	LDP	0(RSP), (R29, R30)
	ADD	$32, RSP
	JMP	(R16) // hotcraft_attach, which frees this memory
failed:
	MOVD	40(R19), R2
	CALL	(R2) // dlerror
	MOVD	R0, R2
	MOVW	64(R19), R0
	MOVD	16(R19), R1
	MOVD	48(R19), R3
	CALL	(R3) // dprintf
	MOVW	68(R19), R0
	MOVD	56(R19), R2
	CALL	(R2) // close
	MOVW	64(R19), R0
	MOVD	56(R19), R2
	CALL	(R2)
	MOVD	ZR, R0
	MOVD	16(RSP), R19
	LDP	0(RSP), (R29, R30)
	ADD	$32, RSP
	RET

// func address() unsafe.Pointer
TEXT ·address(SB), NOSPLIT, $0-8
	MOVD	$·loader(SB), R0
	MOVD	R0, ret+0(FP)
	RET
