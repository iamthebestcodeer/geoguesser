#include "textflag.h"

// Add four weighted rows eight pitches at a time. Keep the scalar
// order of operations, including the separate multiply and add.
TEXT ·addAVX(SB), NOSPLIT, $0-56
 MOVQ acc+0(FP), AX
 MOVQ a+8(FP), BX
 MOVQ b+16(FP), CX
 MOVQ c+24(FP), DX
 MOVQ d+32(FP), SI
 MOVQ w+40(FP), DI
 MOVQ n+48(FP), R8
 VBROADCASTSS (DI), Y0
 VBROADCASTSS 4(DI), Y1
 VBROADCASTSS 8(DI), Y2
 VBROADCASTSS 12(DI), Y3
loop:
 SUBQ $8, R8
 VMULPS (BX)(R8*4), Y0, Y4
 VMULPS (CX)(R8*4), Y1, Y5
 VMULPS (DX)(R8*4), Y2, Y6
 VMULPS (SI)(R8*4), Y3, Y7
 VADDPS Y5, Y4, Y4
 VADDPS Y6, Y4, Y4
 VADDPS Y7, Y4, Y4
 VADDPS (AX)(R8*4), Y4, Y4
 VMOVUPS Y4, (AX)(R8*4)
 JNZ loop
 VZEROUPPER
 RET

// Find the first lane where x <= v[i]. Overlap the last vector with
// the preceding one so even the final load stays within the window.
TEXT ·lowerAVX(SB), NOSPLIT, $0-32
 MOVQ v+0(FP), AX
 MOVQ n+8(FP), CX
 VBROADCASTSS x+16(FP), Y0
 SUBQ $8, CX
 XORQ DX, DX
scan:
 VCMPPS $2, (AX)(DX*4), Y0, Y1
 VMOVMSKPS Y1, BX
 TESTL BX, BX
 JNZ found
 CMPQ DX, CX
 JE end
 ADDQ $8, DX
 CMPQ DX, CX
 CMOVQGT CX, DX
 JMP scan
found:
 BSFL BX, BX
 ADDQ BX, DX
 JMP done
end:
 ADDQ $8, DX
done:
 MOVQ DX, ret+24(FP)
 VZEROUPPER
 RET
