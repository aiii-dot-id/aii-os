//go:build darwin || ios

#include "textflag.h"

TEXT libc_tools_fcntl_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_tools_fcntl(SB)
GLOBL	·libc_tools_fcntl_trampoline_addr(SB), RODATA, $8
DATA	·libc_tools_fcntl_trampoline_addr(SB)/8, $libc_tools_fcntl_trampoline<>(SB)
