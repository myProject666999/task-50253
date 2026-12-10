#include "textflag.h"

// func unmaskAVX2(buf unsafe.Pointer, n uintptr, key uint32, off uintptr)
//
// The parser packs the four wire masking-key bytes big-endian in key. The
// masking position of buf[0] is `off` bytes into the frame payload.
//
// A scalar head aligns the payload position to the four-byte key period, a
// 32-byte AVX2 loop then XORs whole vectors, and a scalar loop drains the
// remainder. The four key bytes live in registers R10..R13 (wire order); the
// routine needs no stack frame (NOSPLIT, $0) and touches no callee-saved
// register, so it cannot perturb the caller across repeated invocations.
TEXT ·unmaskAVX2(SB), NOSPLIT, $0-32
	MOVD buf+0(FP), AX
	MOVD n+8(FP), BX
	MOVL key+16(FP), CX
	MOVD off+24(FP), DI

	TESTQ BX, BX
	JZ done

	// BSWAP makes wire key byte 0 the low byte; the vector broadcast and
	// scalar extraction then share one little-endian representation.
	BSWAPL CX
	MOVD CX, X0
	VPBROADCASTD X0, Y0

	// R10..R13 hold key bytes 0..3 in wire order.
	MOVL CX, R10
	ANDL $0xFF, R10
	MOVL CX, R11
	SHRL $8, R11
	ANDL $0xFF, R11
	MOVL CX, R12
	SHRL $16, R12
	ANDL $0xFF, R12
	MOVL CX, R13
	SHRL $24, R13

	XORL SI, SI                  // index into buf

// Scalar head until (off+index) mod 4 == 0.
head:
	CMPQ SI, BX
	JGE doneTail
	MOVL DI, DX
	ADDL SI, DX
	ANDL $3, DX                 // DX = key-byte index
	JZ vectorSetup
	CMPL DX, $1
	JE hk1
	CMPL DX, $2
	JE hk2
	MOVL R13, R14               // index 3
	JMP happly
hk1:
	MOVL R11, R14
	JMP happly
hk2:
	MOVL R12, R14
happly:
	MOVBLZX (AX)(SI*1), R15
	XORL R14, R15
	MOVB R15, (AX)(SI*1)
	INCQ SI
	JMP head

vectorSetup:
	MOVQ BX, R9
	SUBQ SI, R9                 // bytes left
vectorLoop:
	CMPQ R9, $32
	JL tail
	VMOVDQU (AX)(SI*1), Y1
	VPXOR Y0, Y1, Y1
	VMOVDQU Y1, (AX)(SI*1)
	ADDQ $32, SI
	SUBQ $32, R9
	JMP vectorLoop

tail:
	TESTQ R9, R9
	JZ doneTail
	MOVL DI, DX
	ADDL SI, DX
	ANDL $3, DX
	CMPL DX, $1
	JE tk1
	CMPL DX, $2
	JE tk2
	CMPL DX, $3
	JE tk3
	MOVL R10, R14               // index 0
	JMP tapply
tk1:
	MOVL R11, R14
	JMP tapply
tk2:
	MOVL R12, R14
	JMP tapply
tk3:
	MOVL R13, R14
tapply:
	MOVBLZX (AX)(SI*1), R15
	XORL R14, R15
	MOVB R15, (AX)(SI*1)
	INCQ SI
	DECQ R9
	JMP tail

doneTail:
	VZEROUPPER
done:
	RET
