; CHGET's empty-buffer path for the pinned C-BIOS MAIN ROM. Execute after
; H.CHGE and CHGET's HL/DE save, then resume its ordinary buffer handling.

                org     $1DA0

CSRSW           equ     $FCA9
SCRMOD          equ     $FCAF
GETPNT          equ     $F3FA
PUTPNT          equ     $F3F8
chget_retry     equ     MODEL_CHGET_RETRY
erase_cursor    equ     MODEL_ERASE_CURSOR
draw_cursor     equ     MODEL_DRAW_CURSOR

                push    bc
                ld      a,(SCRMOD)
                cp      2
                jr      nc,wait_without_cursor
                ld      a,(CSRSW)
                cp      1
                jr      z,wait_without_cursor
                push    af
                ld      a,1
                ld      (CSRSW),a
                call    draw_cursor
                call    wait_for_key
                call    erase_cursor
                pop     af
                ld      (CSRSW),a
                jr      resume

wait_without_cursor:
                call    wait_for_key
resume:
                pop     bc
                jp      chget_retry

; Test the BIOS keyboard queue before sleeping, with EI taking effect
; after HALT. A buffered byte goes straight back to CHGET for consumption.
wait_for_key:
                di
                ld      hl,(GETPNT)
                ld      de,(PUTPNT)
                rst     $20
                jr      nz,key_ready
                ei
                halt
                jr      wait_for_key
key_ready:
                ei
                ret

                assert  $ <= $1E00
