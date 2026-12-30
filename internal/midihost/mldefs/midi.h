/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef MLDEFS_MIDI_H
#define MLDEFS_MIDI_H
#include "mlcore/datatype.h"
typedef struct mmd_synth mmd_synth_t;
/* Time is relative to this synth's rendered timeline, in 100-ns units.
 * Message is status | data1<<8 | data2<<16, with no running status. */
typedef struct mmd_event {
    u64 time;
    u32 message;
    u32 reserved;
} mmd_event_t;
typedef struct mmd_info {
    u64 time;
    u32 rate, polyphony, queued, capacity, error, banks;
} mmd_info_t;
#define MMD_NOW (~(u64)0)
#define MMD_QUEUE_CAPACITY 1024u
#define MMD_MAX_SYSEX 4096u
#define MMD_MAX_BANK_SIZE 268435456u
#define MMD_MAX_BANKS 8u
#define MMD_RESET_RELEASE 0u
#define MMD_RESET_KILL 1u
#define MMD_EFFECT_REVERB 1u
#define MMD_EFFECT_CHORUS 2u
#endif
