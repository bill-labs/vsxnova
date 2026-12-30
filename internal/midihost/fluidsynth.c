//go:build cgo

/* SPDX-License-Identifier: GPL-3.0-or-later */
/* FluidSynth implementation shared by native applications and the MIDI host C interface. */
#include <fluidsynth.h>
#include <stdatomic.h>
#include <stdlib.h>
#include <stdio.h>
#include <string.h>
#include <limits.h>
#include "midi_host.h"
#include "mlcore/error.h"

typedef struct bank_image {
    struct bank_image *next;
    u8 *data;
    FILE *file;
    u64 size;
    u32 memory_size, id;
    int offset;
} bank_image;
typedef struct bank_cursor {
    bank_image *image;
    u64 pos;
} bank_cursor;
typedef struct scheduled {
    u64 frame;
    u32 message, size, sysex_slot;
    int change_bank_select, bank_select;
} scheduled;
struct mmd_synth {
    fluid_settings_t *settings;
    fluid_synth_t *fluid;
    bank_image *banks;
    u64 frame, memory_bank_bytes;
    u32 rate, polyphony, count, bank_count, error;
    int native_bank_select, bank_select, pending_bank_selects, bank_select_overridden;
    unsigned drum_channels;
    int program_bank[16];
    scheduled queue[MMD_QUEUE_CAPACITY];
    /* A message keeps its slot until playback. Sorting the queue only moves
     * descriptors. Reserve enough slots to preserve the full queue capacity. */
    u32 sysex_used, sysex_free_count;
    u16 sysex_free[MMD_QUEUE_CAPACITY];
    u8 sysex_data[MMD_QUEUE_CAPACITY][MMD_MAX_SYSEX];
};

static const char *const bank_select_modes[] = {"gs", "gm", "xg", "mma"};
static atomic_ullong next_bank_serial;
enum { DEFAULT_DRUM_CHANNELS = 1 << 9 };

static int channel_bank(mmd_synth_t *s, int ch) {
    int font, bank = 0, program;
    fluid_synth_get_program(s->fluid, ch, &font, &bank, &program);
    return bank;
}

static void remember_program_banks(mmd_synth_t *s) {
    for (int ch = 0; ch < 16; ++ch)
        s->program_bank[ch] = channel_bank(s, ch);
}

retcode_t mmd_host_init(void) {
    const char *drivers[] = {NULL};
    return fluid_audio_driver_register(drivers) == FLUID_OK ? OK : ERR_DEVICE_IO_ERROR;
}

/* The URI is constructed only here, never accepted from an application. Its
 * pointer names a C-owned bank source, which can read from a file or memory.
 * The serial keeps FluidSynth's sample cache from matching an image whose
 * address was reused while voices from an unloaded bank still own samples.
 * Dynamic sample loading is disabled; cursors are bounded and independently owned. */
static void *bank_open(const char *uri) {
    void *ptr = NULL;
    unsigned long long serial;
    int end = 0;
    bank_cursor *c;
    if (sscanf(uri, "microlib-bank:%p:%llu%n", &ptr, &serial, &end) != 2 || uri[end] || !ptr)
        return NULL;
    bank_image *image = ptr;
    if (!image->file && !image->data)
        return NULL;
    c = malloc(sizeof(*c));
    if (c) {
        c->image = image;
        c->pos = 0;
    }
    return c;
}
static int bank_read(void *buf, fluid_long_long_t n, void *handle) {
    bank_cursor *c = handle;
    if (n < 0 || (u64)n > c->image->size - c->pos)
        return FLUID_FAILED;
    if (c->image->file) {
        if (fseek(c->image->file, (long)c->pos, SEEK_SET) ||
            fread(buf, 1, (size_t)n, c->image->file) != (size_t)n)
            return FLUID_FAILED;
    } else {
        memcpy(buf, c->image->data + c->pos, (size_t)n);
    }
    c->pos += (u64)n;
    return FLUID_OK;
}
static int bank_seek(void *handle, fluid_long_long_t offset, int origin) {
    bank_cursor *c = handle;
    u64 pos, delta;
    if (origin == SEEK_SET)
        pos = 0;
    else if (origin == SEEK_CUR)
        pos = c->pos;
    else if (origin == SEEK_END)
        pos = c->image->size;
    else
        return FLUID_FAILED;
    if (offset < 0) {
        delta = (u64)(-(offset + 1)) + 1;
        if (delta > pos)
            return FLUID_FAILED;
        pos -= delta;
    } else {
        if ((u64)offset > c->image->size - pos)
            return FLUID_FAILED;
        pos += (u64)offset;
    }
    c->pos = pos;
    return FLUID_OK;
}
static fluid_long_long_t bank_tell(void *handle) {
    return ((bank_cursor *)handle)->pos;
}
static int bank_close(void *handle) {
    free(handle);
    return FLUID_OK;
}
static void discard_music_events(mmd_synth_t *s) {
    u32 i, kept = 0;
    for (i = 0; i < s->count; ++i) {
        if (s->queue[i].change_bank_select)
            s->queue[kept++] = s->queue[i];
    }
    s->count = kept;
    s->sysex_used = s->sysex_free_count = 0;
}
retcode_t mmd_close(mmd_synth_t *s) {
    bank_image *b, *next;
    if (!s)
        return OK;
    if (s->fluid)
        delete_fluid_synth(s->fluid);
    if (s->settings)
        delete_fluid_settings(s->settings);
    for (b = s->banks; b; b = next) {
        next = b->next;
        free(b->data);
        free(b);
    }
    free(s);
    return OK;
}
retcode_t mmd_open(mmd_synth_t **out, u32 rate, u32 polyphony) {
    return mmd_host_open(out, rate, polyphony, NULL);
}
retcode_t mmd_host_open(mmd_synth_t **out, u32 rate, u32 polyphony, const char *bank_select) {
    mmd_synth_t *s;
    fluid_sfloader_t *loader;
    int mode = MMD_BANK_GS;
    if (!out)
        return ERR_INVALID_ARGUMENT;
    *out = NULL;
    if (!rate)
        rate = 48000;
    if (!polyphony)
        polyphony = 256;
    if (rate < 8000 || rate > 192000 || polyphony > MMD_HOST_MAX_POLYPHONY)
        return ERR_INVALID_ARGUMENT;
    if (bank_select) {
        for (; mode <= MMD_BANK_MMA; ++mode)
            if (strcmp(bank_select, bank_select_modes[mode]) == 0)
                break;
        if (mode > MMD_BANK_MMA)
            return ERR_INVALID_ARGUMENT;
    }
    s = calloc(1, sizeof(*s));
    if (!s)
        return ERR_OUT_OF_MEMORY;
    s->rate = rate;
    s->polyphony = polyphony;
    s->native_bank_select = s->bank_select = mode;
    s->drum_channels = DEFAULT_DRUM_CHANNELS;
    s->program_bank[9] = 128;
    s->settings = new_fluid_settings();
    if (!s->settings)
        goto oom;
    if (fluid_settings_setnum(s->settings, "synth.sample-rate", rate) != FLUID_OK ||
        fluid_settings_setint(s->settings, "synth.polyphony", (int)polyphony) != FLUID_OK ||
        fluid_settings_setint(s->settings, "synth.cpu-cores", 1) != FLUID_OK ||
        fluid_settings_setint(s->settings, "synth.threadsafe-api", 0) != FLUID_OK ||
        fluid_settings_setint(s->settings, "synth.dynamic-sample-loading", 0) != FLUID_OK)
        goto oom;
    if (bank_select && fluid_settings_setstr(s->settings, "synth.midi-bank-select", bank_select) != FLUID_OK) {
        mmd_close(s);
        return ERR_DEVICE_IO_ERROR;
    }
    s->fluid = new_fluid_synth(s->settings);
    if (!s->fluid)
        goto oom;
    loader = new_fluid_defsfloader(s->settings);
    if (!loader)
        goto oom;
    if (fluid_sfloader_set_callbacks(loader, bank_open, bank_read, bank_seek, bank_tell,
                                     bank_close) != FLUID_OK) {
        delete_fluid_sfloader(loader);
        goto oom;
    }
    fluid_synth_add_sfloader(s->fluid, loader);
    fluid_synth_set_gain(s->fluid, 0.2f);
    if (mmd_set_effects(s, MMD_EFFECT_REVERB | MMD_EFFECT_CHORUS) != OK)
        goto oom;
    *out = s;
    return OK;
oom:
    mmd_close(s);
    return ERR_OUT_OF_MEMORY;
}
static retcode_t load_soundfont(mmd_synth_t *s, const void *data, FILE *file, u64 size,
                                int offset, int reset_programs, u32 *id) {
    bank_image *b;
    char uri[80];
    int n;
    if (!s || (!data && !file) || !id || !size || offset < -16383 || offset > 16383)
        return ERR_INVALID_ARGUMENT;
    if (data && s->memory_bank_bytes + size > MMD_MAX_BANK_SIZE)
        return ERR_FILE_TOO_BIG;
    if (s->bank_count == MMD_MAX_BANKS)
        return ERR_TOO_MANY_FILES;
    b = calloc(1, sizeof(*b));
    if (!b)
        return ERR_OUT_OF_MEMORY;
    if (data) {
        b->memory_size = (u32)size;
        b->data = malloc(b->memory_size);
        if (!b->data) {
            free(b);
            return ERR_OUT_OF_MEMORY;
        }
        memcpy(b->data, data, b->memory_size);
    }
    b->file = file;
    b->size = size;
    b->offset = offset;
    unsigned long long serial = atomic_fetch_add_explicit(&next_bank_serial, 1, memory_order_relaxed);
    snprintf(uri, sizeof(uri), "microlib-bank:%p:%llu", (void *)b, serial);
    n = fluid_synth_sfload(s->fluid, uri, reset_programs);
    /* With dynamic loading disabled, FluidSynth has loaded the samples. */
    b->file = NULL;
    if (n < 0) {
        free(b->data);
        free(b);
        return ERR_INVALID_FORMAT;
    }
    b->id = (u32)n;
    b->next = s->banks;
    s->banks = b;
    s->bank_count++;
    s->memory_bank_bytes += b->memory_size;
    if (offset && fluid_synth_set_bank_offset(s->fluid, n, offset) != FLUID_OK) {
        if (fluid_synth_sfunload(s->fluid, n, 0) == FLUID_OK) {
            s->banks = b->next;
            s->bank_count--;
            s->memory_bank_bytes -= b->memory_size;
            free(b->data);
            free(b);
        }
        return ERR_DEVICE_IO_ERROR;
    }
    *id = b->id;
    if (reset_programs)
        remember_program_banks(s);
    return OK;
}
retcode_t mmd_load_bank_memory(mmd_synth_t *s, const void *data, u32 size, u32 *id) {
    return load_soundfont(s, data, NULL, size, 0, 1, id);
}
retcode_t mmd_host_load_soundfont(mmd_synth_t *s, const void *data, u32 size, int offset, u32 *id) {
    return load_soundfont(s, data, NULL, size, offset, 0, id);
}
retcode_t mmd_host_reset_programs(mmd_synth_t *s) {
    if (!s)
        return ERR_INVALID_ARGUMENT;
    if (fluid_synth_program_reset(s->fluid) != FLUID_OK)
        return ERR_DEVICE_IO_ERROR;
    remember_program_banks(s);
    return OK;
}

u32 mmd_host_read_presets(mmd_synth_t *s, u32 index, int restart,
                          mmd_preset_entry_t *out, u32 capacity) {
    if (!s || !out || index >= s->bank_count)
        return 0;
    fluid_sfont_t *font = fluid_synth_get_sfont(s->fluid, index);
    if (!font)
        return 0;
    int offset = fluid_synth_get_bank_offset(s->fluid, fluid_sfont_get_id(font));
    if (restart)
        fluid_sfont_iteration_start(font);
    u32 count;
    for (count = 0; count < capacity; ++count) {
        fluid_preset_t *preset = fluid_sfont_iteration_next(font);
        if (!preset)
            break;
        const char *name = fluid_preset_get_name(preset);
        out[count].bank = fluid_preset_get_banknum(preset) + offset;
        out[count].program = fluid_preset_get_num(preset);
        snprintf(out[count].name, sizeof(out[count].name), "%s", name ? name : "");
    }
    return count;
}

/* Reassign the programs already chosen by the guest. An unfinished Bank
 * Select must remain pending until the next Program Change. */
static void restore_programs(mmd_synth_t *s, const int pending[16], const int programs[16]) {
    for (int ch = 0; ch < 16; ++ch) {
        fluid_synth_bank_select(s->fluid, ch, s->program_bank[ch]);
        if (programs[ch] >= 0 && programs[ch] < 128)
            fluid_synth_program_change(s->fluid, ch, programs[ch]);
        else
            fluid_synth_unset_program(s->fluid, ch);
        fluid_synth_bank_select(s->fluid, ch, pending[ch]);
    }
}

static int retire_soundfont(mmd_synth_t *s, bank_image **link) {
    bank_image *b = *link;
    if (fluid_synth_sfunload(s->fluid, b->id, 0) != FLUID_OK)
        return 0;
    /* With dynamic sample loading disabled, the loader buffer is independent
     * of the decoded samples retained by any still-playing voices. */
    *link = b->next;
    s->bank_count--;
    s->memory_bank_bytes -= b->memory_size;
    free(b->data);
    free(b);
    return 1;
}

retcode_t mmd_host_replace_soundfonts(mmd_synth_t *s, mmd_synth_t *prepared) {
    bank_image **order[MMD_MAX_BANKS], **link, *old, *b;
    int pending[16], programs[16];
    u32 count = 0;
    if (!s || !prepared || s == prepared || !prepared->bank_count ||
        prepared->bank_count > MMD_MAX_BANKS ||
        fluid_synth_get_active_voice_count(prepared->fluid) != 0)
        return ERR_INVALID_ARGUMENT;
    for (int ch = 0; ch < 16; ++ch) {
        if (fluid_synth_get_channel_preset(prepared->fluid, ch))
            return ERR_INVALID_ARGUMENT;
        int font;
        if (fluid_synth_get_program(s->fluid, ch, &font, &pending[ch], &programs[ch]) != FLUID_OK)
            return ERR_DEVICE_IO_ERROR;
    }
    /* FluidSynth refreshes selected presets after each add or removal. Make
     * one selection when the entire stack is in place. */
    for (int ch = 0; ch < 16; ++ch) {
        fluid_synth_unset_program(prepared->fluid, ch);
        fluid_synth_unset_program(s->fluid, ch);
    }
    for (link = &prepared->banks; *link; link = &(*link)->next)
        order[count++] = link;
    old = s->banks;
    /* The prepared list and FluidSynth stack are highest priority first.
     * Add the lowest priority font first since each add pushes onto the top. */
    while (count) {
        link = order[--count];
        b = *link;
        fluid_sfont_t *font = fluid_synth_get_sfont_by_id(prepared->fluid, b->id);
        if (!font || fluid_synth_remove_sfont(prepared->fluid, font) != FLUID_OK)
            goto rollback;
        int id = fluid_synth_add_sfont(s->fluid, font);
        if (id == FLUID_FAILED) {
            /* A failed add leaves ownership with us. Return it to the donor
             * so its normal destruction path can release the loaded bank. */
            int restored = fluid_synth_add_sfont(prepared->fluid, font);
            if (restored != FLUID_FAILED)
                b->id = (u32)restored;
            goto rollback;
        }
        *link = b->next;
        prepared->bank_count--;
        prepared->memory_bank_bytes -= b->memory_size;
        b->id = (u32)id;
        b->next = s->banks;
        s->banks = b;
        s->bank_count++;
        s->memory_bank_bytes += b->memory_size;
        if (b->offset && fluid_synth_set_bank_offset(s->fluid, id, b->offset) != FLUID_OK)
            goto rollback;
    }
    for (link = &s->banks; *link != old; link = &(*link)->next) {
    }
    while (*link) {
        if (!retire_soundfont(s, link)) {
            restore_programs(s, pending, programs);
            return ERR_DEVICE_IO_ERROR;
        }
    }
    restore_programs(s, pending, programs);
    return OK;

rollback:
    while (s->banks != old && retire_soundfont(s, &s->banks)) {
    }
    restore_programs(s, pending, programs);
    return ERR_DEVICE_IO_ERROR;
}
static retcode_t load_soundfont_file(mmd_synth_t *s, const char *path, int offset,
                                     int reset_programs, u32 *id) {
    FILE *f;
    long size;
    retcode_t err;
    if (!s || !path || !id)
        return ERR_INVALID_ARGUMENT;
    f = fopen(path, "rb");
    if (!f)
        return ERR_FILE_NOT_FOUND;
    if (fseek(f, 0, SEEK_END) || (size = ftell(f)) < 0) {
        fclose(f);
        return ERR_DEVICE_IO_ERROR;
    }
    if (!size) {
        fclose(f);
        return ERR_INVALID_FORMAT;
    }
    err = load_soundfont(s, NULL, f, (u64)size, offset, reset_programs, id);
    fclose(f);
    return err;
}
retcode_t mmd_load_bank(mmd_synth_t *s, const u8 *path, u32 *id) {
    return load_soundfont_file(s, (const char *)path, 0, 1, id);
}
retcode_t mmd_host_load_soundfont_file(mmd_synth_t *s, const char *path, int offset, u32 *id) {
    return load_soundfont_file(s, path, offset, 0, id);
}
retcode_t mmd_unload_bank(mmd_synth_t *s, u32 id) {
    bank_image **p, *b;
    if (!s)
        return ERR_INVALID_ARGUMENT;
    for (p = &s->banks; (b = *p) != NULL; p = &b->next)
        if (b->id == id) {
            if (fluid_synth_sfunload(s->fluid, (int)id, 1) != FLUID_OK)
                return ERR_DEVICE_IO_ERROR;
            *p = b->next;
            s->bank_count--;
            s->memory_bank_bytes -= b->memory_size;
            free(b->data);
            free(b);
            remember_program_banks(s);
            return OK;
        }
    return ERR_INVALID_ARGUMENT;
}
retcode_t mmd_select_program(mmd_synth_t *s, u32 ch, u32 id, u32 bank, u32 program) {
    bank_image *b;
    if (!s || ch >= 16 || bank > 16383 || program > 127)
        return ERR_INVALID_ARGUMENT;
    for (b = s->banks; b && b->id != id; b = b->next) {
    }
    if (!b)
        return ERR_INVALID_ARGUMENT;
    if (fluid_synth_program_select(s->fluid, (int)ch, (int)id, (int)bank, (int)program) != FLUID_OK)
        return ERR_NOT_SUPPORTED;
    s->program_bank[ch] = channel_bank(s, ch);
    return OK;
}
static int message_valid(u32 m) {
    u32 status = m & 255, a = (m >> 8) & 255, b = (m >> 16) & 255;
    if (m >> 24 || status < 0x80 || status >= 0xf0 || a > 127 || b > 127)
        return 0;
    return (status & 0xe0) != 0xc0 || b == 0;
}
static int frame_at(mmd_synth_t *s, u64 time, u64 *frame) {
    u64 whole, fraction;
    if (time == MMD_NOW) {
        *frame = s->frame;
        return 1;
    }
    whole = time / 10000000;
    fraction = (time % 10000000) * s->rate;
    if (whole > ((u64)-1 - s->rate) / s->rate)
        return 0;
    *frame = whole * s->rate + (fraction + 9999999) / 10000000;
    if (*frame < s->frame)
        *frame = s->frame; /* late events apply at next render boundary */
    return 1;
}
static void insert(mmd_synth_t *s, scheduled e) {
    u32 n = s->count;
    while (n && s->queue[n - 1].frame > e.frame) {
        s->queue[n] = s->queue[n - 1];
        --n;
    }
    s->queue[n] = e;
    s->count++;
}
retcode_t mmd_send(mmd_synth_t *s, const mmd_event_t *events, u32 count) {
    u32 i;
    u64 frame;
    if (!s || (count && !events) || count > MMD_QUEUE_CAPACITY)
        return ERR_INVALID_ARGUMENT;
    if (count > MMD_QUEUE_CAPACITY - s->count)
        return ERR_TRY_AGAIN;
    for (i = 0; i < count; ++i)
        if (events[i].reserved || !message_valid(events[i].message) ||
            !frame_at(s, events[i].time, &frame))
            return ERR_INVALID_ARGUMENT;
    for (i = 0; i < count; ++i) {
        scheduled e = {0};
        frame_at(s, events[i].time, &e.frame);
        e.message = events[i].message;
        insert(s, e);
    }
    return OK;
}
retcode_t mmd_host_queue_bank_select(mmd_synth_t *s, u64 time, int mode) {
    scheduled e = {0};
    if (!s || mode < MMD_BANK_GS || mode > MMD_BANK_MMA || !frame_at(s, time, &e.frame))
        return ERR_INVALID_ARGUMENT;
    if (s->count == MMD_QUEUE_CAPACITY)
        return ERR_TRY_AGAIN;
    e.change_bank_select = 1;
    e.bank_select = mode;
    insert(s, e);
    ++s->pending_bank_selects;
    return OK;
}
mmd_bank_select_state_t mmd_host_bank_select_state(const mmd_synth_t *s) {
    if (!s)
        return (mmd_bank_select_state_t){-1, 0};
    return (mmd_bank_select_state_t){s->bank_select, s->pending_bank_selects != 0};
}
retcode_t mmd_sysex(mmd_synth_t *s, u64 time, const u8 *data, u32 size) {
    scheduled e = {0};
    u32 i;
    if (!s || !data || !size || size > MMD_MAX_SYSEX || !frame_at(s, time, &e.frame))
        return ERR_INVALID_ARGUMENT;
    if (s->count == MMD_QUEUE_CAPACITY)
        return ERR_TRY_AGAIN;
    for (i = 0; i < size; ++i)
        if (data[i] > 127)
            return ERR_INVALID_ARGUMENT;
    e.sysex_slot = s->sysex_free_count ? s->sysex_free[--s->sysex_free_count] : s->sysex_used++;
    memcpy(s->sysex_data[e.sysex_slot], data, size);
    e.size = size;
    insert(s, e);
    return OK;
}
retcode_t mmd_reset(mmd_synth_t *s, u32 mode) {
    u32 ch;
    if (!s || mode > MMD_RESET_KILL)
        return ERR_INVALID_ARGUMENT;
    discard_music_events(s);
    s->error = 0;
    for (ch = 0; ch < 16; ++ch) {
        if (mode == MMD_RESET_KILL)
            fluid_synth_all_sounds_off(s->fluid, (int)ch);
        else
            fluid_synth_all_notes_off(s->fluid, (int)ch);
    }
    return OK;
}
retcode_t mmd_set_gain(mmd_synth_t *s, u32 gain) {
    if (!s || gain > 1000)
        return ERR_INVALID_ARGUMENT;
    fluid_synth_set_gain(s->fluid, gain / 1000.0f);
    return OK;
}
retcode_t mmd_set_effects(mmd_synth_t *s, u32 flags) {
    if (!s || flags & ~(MMD_EFFECT_REVERB | MMD_EFFECT_CHORUS))
        return ERR_INVALID_ARGUMENT;
    if (fluid_synth_reverb_on(s->fluid, -1, !!(flags & MMD_EFFECT_REVERB)) != FLUID_OK ||
        fluid_synth_chorus_on(s->fluid, -1, !!(flags & MMD_EFFECT_CHORUS)) != FLUID_OK)
        return ERR_DEVICE_IO_ERROR;
    return OK;
}
retcode_t mmd_host_default_reverb(mmd_reverb_t *r) {
    if (!r)
        return ERR_INVALID_ARGUMENT;
    fluid_settings_t *settings = new_fluid_settings();
    if (!settings)
        return ERR_OUT_OF_MEMORY;
    int ok = fluid_settings_getnum_default(settings, "synth.reverb.room-size", &r->room_size) == FLUID_OK &&
             fluid_settings_getnum_default(settings, "synth.reverb.damp", &r->damping) == FLUID_OK &&
             fluid_settings_getnum_default(settings, "synth.reverb.width", &r->width) == FLUID_OK &&
             fluid_settings_getnum_default(settings, "synth.reverb.level", &r->level) == FLUID_OK;
    delete_fluid_settings(settings);
    return ok ? OK : ERR_DEVICE_IO_ERROR;
}
retcode_t mmd_host_set_reverb(mmd_synth_t *s, const mmd_reverb_t *r) {
    if (!s || !r)
        return ERR_INVALID_ARGUMENT;
    if (fluid_synth_set_reverb_group_roomsize(s->fluid, -1, r->room_size) != FLUID_OK ||
        fluid_synth_set_reverb_group_damp(s->fluid, -1, r->damping) != FLUID_OK ||
        fluid_synth_set_reverb_group_width(s->fluid, -1, r->width) != FLUID_OK ||
        fluid_synth_set_reverb_group_level(s->fluid, -1, r->level) != FLUID_OK)
        return ERR_DEVICE_IO_ERROR;
    return OK;
}
retcode_t mmd_host_default_chorus(mmd_chorus_t *c) {
    if (!c)
        return ERR_INVALID_ARGUMENT;
    fluid_settings_t *settings = new_fluid_settings();
    if (!settings)
        return ERR_OUT_OF_MEMORY;
    int ok = fluid_settings_getnum_default(settings, "synth.chorus.depth", &c->depth_ms) == FLUID_OK &&
             fluid_settings_getnum_default(settings, "synth.chorus.speed", &c->speed_hz) == FLUID_OK &&
             fluid_settings_getnum_default(settings, "synth.chorus.level", &c->level) == FLUID_OK &&
             fluid_settings_getint_default(settings, "synth.chorus.nr", &c->voices) == FLUID_OK;
    c->triangle = 0;
    delete_fluid_settings(settings);
    return ok ? OK : ERR_DEVICE_IO_ERROR;
}
retcode_t mmd_host_set_chorus(mmd_synth_t *s, mmd_chorus_t *c) {
    if (!s || !c)
        return ERR_INVALID_ARGUMENT;
    int type = c->triangle ? FLUID_CHORUS_MOD_TRIANGLE : FLUID_CHORUS_MOD_SINE;
    if (fluid_synth_set_chorus_group_depth(s->fluid, -1, c->depth_ms) != FLUID_OK ||
        fluid_synth_set_chorus_group_speed(s->fluid, -1, c->speed_hz) != FLUID_OK ||
        fluid_synth_set_chorus_group_level(s->fluid, -1, c->level) != FLUID_OK ||
        fluid_synth_set_chorus_group_nr(s->fluid, -1, c->voices) != FLUID_OK ||
        fluid_synth_set_chorus_group_type(s->fluid, -1, type) != FLUID_OK)
        return ERR_DEVICE_IO_ERROR;
    if (fluid_synth_get_chorus_group_depth(s->fluid, 0, &c->depth_ms) != FLUID_OK ||
        fluid_synth_get_chorus_group_speed(s->fluid, 0, &c->speed_hz) != FLUID_OK ||
        fluid_synth_get_chorus_group_level(s->fluid, 0, &c->level) != FLUID_OK ||
        fluid_synth_get_chorus_group_nr(s->fluid, 0, &c->voices) != FLUID_OK ||
        fluid_synth_get_chorus_group_type(s->fluid, 0, &type) != FLUID_OK)
        return ERR_DEVICE_IO_ERROR;
    c->triangle = type == FLUID_CHORUS_MOD_TRIANGLE;
    return OK;
}
int mmd_host_extended_interpolation(void) {
    int major, minor, micro;
    fluid_version(&major, &minor, &micro);
    return major > 2 || (major == 2 && minor >= 6);
}
retcode_t mmd_host_set_quality(mmd_synth_t *s, u32 polyphony, int interpolation) {
    if (!s || !polyphony || polyphony > MMD_HOST_MAX_POLYPHONY)
        return ERR_INVALID_ARGUMENT;
    if (s->polyphony != polyphony && fluid_synth_set_polyphony(s->fluid, (int)polyphony) != FLUID_OK)
        return ERR_DEVICE_IO_ERROR;
    if (fluid_synth_set_interp_method(s->fluid, -1, interpolation) != FLUID_OK) {
        if (s->polyphony != polyphony)
            fluid_synth_set_polyphony(s->fluid, (int)s->polyphony);
        return ERR_DEVICE_IO_ERROR;
    }
    s->polyphony = (u32)fluid_synth_get_polyphony(s->fluid);
    return OK;
}
retcode_t mmd_get_info(mmd_synth_t *s, mmd_info_t *info) {
    if (!s || !info)
        return ERR_INVALID_ARGUMENT;
    info->time = (s->frame / s->rate) * 10000000 + (s->frame % s->rate) * 10000000 / s->rate;
    info->rate = s->rate;
    info->polyphony = s->polyphony;
    info->queued = s->count;
    info->capacity = MMD_QUEUE_CAPACITY;
    info->error = s->error;
    info->banks = s->bank_count;
    return OK;
}
retcode_t mmd_host_diagnostics(mmd_synth_t *s, mmd_diagnostics_t *d) {
    fluid_voice_t *voices[MMD_HOST_MAX_POLYPHONY];
    int ch, i;
    if (!s || !d)
        return ERR_INVALID_ARGUMENT;
    memset(d, 0, sizeof(*d));
    d->rate = s->rate;
    d->polyphony = fluid_synth_get_polyphony(s->fluid);
    fluid_synth_get_voicelist(s->fluid, voices, MMD_HOST_MAX_POLYPHONY, -1);
    for (i = 0; i < MMD_HOST_MAX_POLYPHONY && voices[i]; ++i) {
        ch = fluid_voice_get_channel(voices[i]);
        if (ch >= 0 && ch < 16) {
            ++d->channels[ch].voices;
            ++d->voices;
        }
    }
    for (ch = 0; ch < 16; ++ch) {
        mmd_channel_diagnostics_t *channel = &d->channels[ch];
        fluid_preset_t *preset = fluid_synth_get_channel_preset(s->fluid, ch);
        channel->bank = channel->program = -1;
        if (!preset)
            continue;
        channel->bank = fluid_preset_get_banknum(preset);
        fluid_sfont_t *font = fluid_preset_get_sfont(preset);
        if (font)
            channel->bank += fluid_synth_get_bank_offset(s->fluid, fluid_sfont_get_id(font));
        channel->program = fluid_preset_get_num(preset);
        const char *name = fluid_preset_get_name(preset);
        if (name)
            strncpy(channel->preset, name, sizeof(channel->preset) - 1);
    }
    return OK;
}
static void remember_drum_channel(mmd_synth_t *s, int ch, int drum) {
    if (drum)
        s->drum_channels |= 1u << ch;
    else
        s->drum_channels &= ~(1u << ch);
}

static void reset_bank_select_channels(mmd_synth_t *s, int native_mode) {
    s->drum_channels = DEFAULT_DRUM_CHANNELS;
    s->native_bank_select = native_mode;
    if (!s->bank_select_overridden)
        s->bank_select = native_mode;
    remember_program_banks(s);
}

/* Track channel types set by accepted SysEx. FluidSynth has a setter for
 * channel type, but no getter. The MIDI CC path tracks XG part selection. */
static void remember_sysex_channel_types(mmd_synth_t *s, const u8 *data, u32 size) {
    if (size == 4 && data[0] == 0x7e && data[2] == 0x09 && (data[3] == 1 || data[3] == 3))
        reset_bank_select_channels(s, data[3] == 1 ? MMD_BANK_GM : MMD_BANK_GM2);
    if (size == 7 && data[0] == 0x43 && data[2] == 0x4c &&
        data[3] == 0 && data[4] == 0 && data[5] == 0x7e && data[6] == 0)
        reset_bank_select_channels(s, MMD_BANK_XG);
    if (size != 9 || data[0] != 0x41 || data[2] != 0x42 || data[3] != 0x12)
        return;
    if (data[5] == 0 && data[6] == 0x7f &&
        ((data[4] == 0x40 && data[7] == 0) || (data[4] == 0 && data[7] <= 1))) {
        reset_bank_select_channels(s, MMD_BANK_GS);
    } else if (data[4] == 0x40 && (data[5] & 0xf0) == 0x10 && data[6] == 0x15) {
        int part = data[5] & 15;
        int ch = part == 0 ? 9 : (part < 10 ? part - 1 : part);
        remember_drum_channel(s, ch, data[7] != 0);
        s->program_bank[ch] = channel_bank(s, ch);
    }
}

/* Keep the raw CC in FluidSynth and change only its interpretation as a
 * bank message. Neither channel type nor bank selection reloads a preset. */
static int apply_bank_cc(mmd_synth_t *s, int ch, int control, int value) {
    int native_id, bank, program;
    int drum = (s->drum_channels & (1u << ch)) != 0;
    if (s->bank_select == s->native_bank_select && s->bank_select != MMD_BANK_XG) {
        int rv = fluid_synth_cc(s->fluid, ch, control, value);
        if (rv == FLUID_OK && control == 0 && s->native_bank_select == MMD_BANK_GM2 &&
            (value == 120 || value == 121))
            remember_drum_channel(s, ch, value == 120);
        return rv;
    }
    if (fluid_synth_get_program(s->fluid, ch, &native_id, &bank, &program) != FLUID_OK ||
        fluid_synth_cc(s->fluid, ch, control, value) != FLUID_OK)
        return FLUID_FAILED;

    if (control == 0 && (s->bank_select == MMD_BANK_XG ||
        s->native_bank_select == MMD_BANK_XG || s->native_bank_select == MMD_BANK_GM2)) {
        if (s->bank_select == MMD_BANK_XG) {
            drum = value == 120 || value == 126 || value == 127;
            if (drum)
                bank = 128;
        }
        if (fluid_synth_set_channel_type(s->fluid, ch, drum ? CHANNEL_TYPE_DRUM : CHANNEL_TYPE_MELODIC) != FLUID_OK)
            return FLUID_FAILED;
        remember_drum_channel(s, ch, drum);
    }

    switch (s->bank_select) {
    case MMD_BANK_GS:
        if (control == 0)
            bank = value + (drum ? 128 : 0);
        break;
    case MMD_BANK_XG:
        if (control == 32 && !drum)
            bank = value;
        break;
    case MMD_BANK_MMA:
        bank = control == 0 ? (value << 7) | (bank & 127) : (bank & 0x3f80) | value;
        break;
    }
    return fluid_synth_bank_select(s->fluid, ch, bank);
}

static void apply(mmd_synth_t *s, scheduled *e) {
    u32 m = e->message;
    int ch = m & 15, a = (m >> 8) & 127, b = (m >> 16) & 127, rv = FLUID_FAILED;
    if (e->change_bank_select) {
        s->bank_select = e->bank_select;
        s->bank_select_overridden = 1;
        --s->pending_bank_selects;
        return;
    }
    if (e->size) {
        const u8 *sysex = s->sysex_data[e->sysex_slot];
        int handled = 0;
        rv = fluid_synth_sysex(s->fluid, (const char *)sysex, (int)e->size, NULL, NULL, &handled,
                               0);
        if (!handled)
            s->error = ERR_NOT_SUPPORTED;
        else if (rv == FLUID_OK)
            remember_sysex_channel_types(s, sysex, e->size);
    } else
        switch (m & 0xf0) {
        /* FluidSynth reports FAILED for an unmatched Note Off. Valid MIDI
         * Note Off (including velocity-zero Note On) is an idempotent release. */
        case 0x80:
            fluid_synth_noteoff(s->fluid, ch, a);
            rv = FLUID_OK;
            break;
        case 0x90:
            if (b) {
                rv = fluid_synth_noteon(s->fluid, ch, a, b);
                /* A layered preset may hit the voice limit partway through
                 * a Note On. Keep rendering the allocated voices. */
                if (rv == FLUID_FAILED &&
                    fluid_synth_get_active_voice_count(s->fluid) >= (int)s->polyphony &&
                    fluid_synth_get_channel_preset(s->fluid, ch))
                    rv = FLUID_OK;
            } else {
                fluid_synth_noteoff(s->fluid, ch, a);
                rv = FLUID_OK;
            }
            break;
        case 0xa0:
            rv = fluid_synth_key_pressure(s->fluid, ch, a, b);
            break;
        case 0xb0:
            rv = a == 0 || a == 32 ? apply_bank_cc(s, ch, a, b) : fluid_synth_cc(s->fluid, ch, a, b);
            break;
        case 0xc0:
            rv = fluid_synth_program_change(s->fluid, ch, a);
            if (rv == FLUID_OK)
                s->program_bank[ch] = channel_bank(s, ch);
            break;
        case 0xd0:
            rv = fluid_synth_channel_pressure(s->fluid, ch, a);
            break;
        case 0xe0:
            rv = fluid_synth_pitch_bend(s->fluid, ch, a | (b << 7));
            break;
        }
    if (rv != FLUID_OK)
        s->error = ERR_DEVICE_IO_ERROR;
}
retcode_t mmd_host_render(mmd_synth_t *s, float *pcm, u32 frames) {
    u32 done = 0;
    u64 last;
    if (!s || (frames && !pcm) || frames > 1048576 || s->frame > (u64)-1 - frames)
        return ERR_INVALID_ARGUMENT;
    last = ((u64)-1 / 10000000) * s->rate + (((u64)-1 % 10000000) * s->rate) / 10000000;
    if (s->frame + frames > last)
        return ERR_INTEGER_OUT_OF_RANGE;
    /* A zero-frame call applies events due now without advancing synthesis.
     * Hosts can drain dense equal-time batches through a bounded queue. */
    while (done < frames || (!frames && s->count && s->queue[0].frame <= s->frame)) {
        u32 n = frames - done;
        while (s->count && s->queue[0].frame <= s->frame) {
            scheduled e = s->queue[0];
            apply(s, &e);
            if (e.size)
                s->sysex_free[s->sysex_free_count++] = (u16)e.sysex_slot;
            --s->count;
            memmove(s->queue, s->queue + 1, s->count * sizeof(s->queue[0]));
        }
        if (done == frames)
            break;
        if (n > 64)
            n = 64; /* Bound the synth's internal event quantization. */
        if (s->count && s->queue[0].frame - s->frame < n)
            n = (u32)(s->queue[0].frame - s->frame);
        if (fluid_synth_write_float(s->fluid, (int)n, pcm + done * 2, 0, 2, pcm + done * 2, 1, 2) !=
            FLUID_OK)
            return ERR_DEVICE_IO_ERROR;
        done += n;
        s->frame += n;
    }
    return OK;
}

mmd_render_status_t mmd_host_render_status(mmd_synth_t *s, float *pcm, u32 frames) {
    retcode_t result = mmd_host_render(s, pcm, frames);
    return (mmd_render_status_t){result, result == OK ? s->error : 0};
}
