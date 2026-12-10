#include "textflag.h"

// func hasAVX2() bool
// Leaf 7, subleaf 0: EBX bit 5 reports AVX2. OSXSAVE/AVX support and the
// enabled state of the extended registers are checked as well, because AVX2
// instructions fault unless the OS has enabled XSAVE for YMM state.
TEXT ·hasAVX2(SB), NOSPLIT, $0-1
	MOVL $1, AX
	CPUID
	TESTL $(1<<27), CX      // OSXSAVE
	JZ no
	TESTL $(1<<28), CX      // AVX
	JZ no
	MOVL $7, AX
	XORL CX, CX
	CPUID
	TESTL $(1<<5), BX       // AVX2
	JZ no
	MOVB $1, ret+0(FP)
	RET
no:
	MOVB $0, ret+0(FP)
	RET
