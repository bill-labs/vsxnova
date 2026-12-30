/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef MIDI_HOST_H
#define MIDI_HOST_H
#include "mlcore/datatype.h"
#include "mlfunc/midi.h"
/* Disable FluidSynth's audio driver probing as an optional process-wide policy.
 * Embedders that share FluidSynth decide whether to apply this policy. Call
 * once at startup, before creating any FluidSynth objects or threads. */
retcode_t mmd_host_init(void);
retcode_t mmd_host_open(mmd_synth_t **out, u32 rate, u32 polyphony, const char *bank_select);
enum mmd_bank_select {
    MMD_BANK_GS, MMD_BANK_GM, MMD_BANK_XG, MMD_BANK_MMA, MMD_BANK_GM2
};
retcode_t mmd_host_queue_bank_select(mmd_synth_t *synth, u64 time, int mode);
typedef struct {
    int mode, pending;
} mmd_bank_select_state_t;

mmd_bank_select_state_t mmd_host_bank_select_state(const mmd_synth_t *synth);
retcode_t mmd_host_load_soundfont(mmd_synth_t *synth, const void *data, u32 size, int offset, u32 *id);
retcode_t mmd_host_load_soundfont_file(mmd_synth_t *synth, const char *path, int offset, u32 *id);
retcode_t mmd_host_reset_programs(mmd_synth_t *synth);
/* Move unselected SoundFonts from a prepared synth onto the live synth. */
retcode_t mmd_host_replace_soundfonts(mmd_synth_t *synth, mmd_synth_t *prepared);
typedef struct {
    int bank, program;
    char name[64];
} mmd_preset_entry_t;

/* Read a batch in stack order. Set restart for the first batch of each font. */
u32 mmd_host_read_presets(mmd_synth_t *synth, u32 index, int restart,
                          mmd_preset_entry_t *out, u32 capacity);
typedef struct {
    double room_size, damping, width, level;
} mmd_reverb_t;

retcode_t mmd_host_default_reverb(mmd_reverb_t *reverb);
retcode_t mmd_host_set_reverb(mmd_synth_t *synth, const mmd_reverb_t *reverb);
typedef struct {
    double depth_ms, speed_hz, level;
    int voices, triangle;
} mmd_chorus_t;

retcode_t mmd_host_default_chorus(mmd_chorus_t *chorus);
/* On success, returns the settings reported by the synthesizer. */
retcode_t mmd_host_set_chorus(mmd_synth_t *synth, mmd_chorus_t *chorus);

#define MMD_HOST_MAX_POLYPHONY 1024
int mmd_host_extended_interpolation(void);
retcode_t mmd_host_set_quality(mmd_synth_t *synth, u32 polyphony, int interpolation);
typedef struct {
    int voices, bank, program;
    char preset[64];
} mmd_channel_diagnostics_t;
typedef struct {
    u32 rate;
    int voices, polyphony;
    mmd_channel_diagnostics_t channels[16];
} mmd_diagnostics_t;

retcode_t mmd_host_diagnostics(mmd_synth_t *synth, mmd_diagnostics_t *diagnostics);
/* Embedding-side only. Serialize every operation on a synth, including render.
 * Pump from the host audio timeline. No guest build links this implementation.
 * Interleaved normalized stereo float; never opens a physical device or creates a thread. */
retcode_t mmd_host_render(mmd_synth_t *synth, float *pcm, u32 frames);
typedef struct {
    retcode_t status;
    u32 event_status;
} mmd_render_status_t;

mmd_render_status_t mmd_host_render_status(mmd_synth_t *synth, float *pcm, u32 frames);
#endif
