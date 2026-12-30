/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef MLFUNC_MIDI_H
#define MLFUNC_MIDI_H
#include "mldefs/midi.h"
#include "mlcore/datatype.h"
/* Always host-rendered. No FluidSynth types or PCM buffers in the guest API. */
retcode_t mmd_open(mmd_synth_t **out, u32 rate, u32 polyphony);
retcode_t mmd_close(mmd_synth_t *synth);
retcode_t mmd_load_bank(mmd_synth_t *synth, const u8 *path, u32 *bank);
retcode_t mmd_load_bank_memory(mmd_synth_t *synth, const void *data, u32 size, u32 *bank);
retcode_t mmd_unload_bank(mmd_synth_t *synth, u32 bank);
retcode_t mmd_select_program(mmd_synth_t *synth, u32 channel, u32 bank, u32 preset_bank,
                             u32 program);
retcode_t mmd_send(mmd_synth_t *synth, const mmd_event_t *events, u32 count);
retcode_t mmd_sysex(mmd_synth_t *synth, u64 time, const u8 *data, u32 size);
retcode_t mmd_reset(mmd_synth_t *synth, u32 mode);
retcode_t mmd_set_gain(mmd_synth_t *synth, u32 gain);
retcode_t mmd_set_effects(mmd_synth_t *synth, u32 flags);
retcode_t mmd_get_info(mmd_synth_t *synth, mmd_info_t *info);
#endif
