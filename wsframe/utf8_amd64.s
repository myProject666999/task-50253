#include "textflag.h"

// func contBytesInRangeAVX2(base unsafe.Pointer, n uintptr) bool
//
// Returns true when every byte in base[:n] lies in [0x80,0xBF]. It is a fast
// pre-screen on continuation-byte regions of three-byte UTF-8 runs; leader
// handling stays in portable Go. The comparison is built from unsigned min
// and equality primitives and the per-lane result collapsed with VPMOVMSKB,
// so the success condition is a simple register compare against 0xFFFFFFFF.
//
// Stack ABI: base(0) n(8); result bool(16); frame $0, args 17 bytes.
TEXT ·contBytesInRangeAVX2(SB), NOSPLIT, $0-17
	MOVD base+0(FP), AX
	MOVD n+8(FP), BX
	XORL SI, SI

	MOVD $0x80808080, CX
	MOVD CX, X0
	VPBROADCASTD X0, Y8               // lo = 0x80
	MOVD $0xBFBFBFBF, CX
	MOVD CX, X0
	VPBROADCASTD X0, Y9               // hi = 0xBF

	CMPQ BX, $32
	JL tailLoop

vecLoop:
	VMOVDQU (AX)(SI*1), Y1
	// goodLo lanes are 0xFF where b >= lo: min(b,lo)==lo.
	VPMINUB Y1, Y8, Y2
	VPCMPEQB Y2, Y8, Y3
	// goodHi lanes are 0xFF where b <= hi: min(b,hi)==b.
	VPMINUB Y1, Y9, Y4
	VPCMPEQB Y4, Y1, Y5
	VPAND Y3, Y5, Y6                  // 0xFF only where both hold
	VPMOVMSKB Y6, DX
	CMPL DX, $-1                      // all 32 lanes good => mask 0xFFFFFFFF
	JNE fail
	ADDQ $32, SI
	SUBQ $32, BX
	CMPQ BX, $32
	JGE vecLoop

tailLoop:
	TESTQ BX, BX
	JZ allOK
	MOVBLZX (AX)(SI*1), DX
	CMPL DX, $0x80
	JL fail
	CMPL DX, $0xBF
	JG fail
	INCQ SI
	DECQ BX
	JMP tailLoop

fail:
	VZEROUPPER
	MOVB $0, ret+16(FP)
	RET

allOK:
	VZEROUPPER
	MOVB $1, ret+16(FP)
	RET
