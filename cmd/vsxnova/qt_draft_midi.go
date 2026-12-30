// SPDX-License-Identifier: GPL-3.0-or-later
//go:build msxqt

package main

/*
#include <stdint.h>
*/
import "C"

import (
	"context"
	"maps"
	"slices"
	"sync"

	"go.one-one.info/vsxnova/internal/midihost/receiver"
)

type qtDraftMIDIResult struct {
	opts    options
	catalog qtPresetCatalog
}

// The desktop owns the draft and result channel. The worker reads a snapshot
// and releases its catalog engine before handing the instrument list back.
type qtDraftMIDI struct {
	worker  sync.Mutex
	preview qtMIDIPreview
	ctx     context.Context
	cancel  context.CancelFunc
	pending <-chan qtDraftMIDIResult
	result  qtDraftMIDIResult
}

func (d *qtDraftMIDI) start(profile qtProfile) {
	d.stop()
	profile.Values = maps.Clone(profile.Values)
	profile.SoundFonts = slices.Clone(profile.SoundFonts)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan qtDraftMIDIResult, 1)
	d.ctx, d.cancel, d.pending = ctx, cancel, result
	go func() {
		d.worker.Lock()
		defer d.worker.Unlock()
		if ctx.Err() == nil {
			result <- loadDraftMIDIPresets(ctx, profile)
		}
	}()
}

func loadDraftMIDIPresets(ctx context.Context, profile qtProfile) qtDraftMIDIResult {
	var opts options
	spec := profile.midiDeviceSpec()
	if spec == "" {
		return qtDraftMIDIResult{catalog: qtPresetCatalog{err: errPreviewUnavailable}}
	}
	if err := opts.addDevice(spec); err != nil {
		return qtDraftMIDIResult{catalog: qtPresetCatalog{err: err}}
	}
	// Enumeration only needs a temporary receiver at a supported sample rate.
	const rate = 44100
	if opts.muntROMs.Control != "" {
		synth, err := receiver.NewMunt(ctx, rate, opts.muntROMs)
		if err != nil {
			return qtDraftMIDIResult{catalog: qtPresetCatalog{err: err}}
		}
		defer synth.Close()
		if programs, ok := synth.(receiver.ProgramCatalog); ok {
			return qtDraftMIDIResult{opts: opts, catalog: newQTProgramCatalog(programs.Programs())}
		}
		return qtDraftMIDIResult{catalog: qtPresetCatalog{err: errPreviewUnavailable}}
	}
	engine, err := receiver.PrepareSoundFonts(ctx, rate, fluidSoundFonts(opts.soundFonts))
	if err != nil {
		return qtDraftMIDIResult{catalog: qtPresetCatalog{err: err}}
	}
	defer engine.Close()
	return qtDraftMIDIResult{opts: opts, catalog: newQTPresetCatalog(engine.SoundFontPresets())}
}

func (d *qtDraftMIDI) presets(query string, font int) (map[string]any, error) {
	if d.pending != nil {
		select {
		case d.result = <-d.pending:
			d.pending = nil
		default:
			return map[string]any{"Loading": true}, nil
		}
	}
	if d.result.catalog.err != nil {
		return nil, d.result.catalog.err
	}
	return d.result.catalog.describe(d.result.opts.soundFonts, query, font), nil
}

func (d *qtDraftMIDI) stop() {
	if d.cancel != nil {
		d.cancel()
	}
	d.ctx, d.cancel, d.pending = nil, nil, nil
	d.result = qtDraftMIDIResult{}
	d.preview.stop()
}

//export msxStartDraftMIDIPresets
func msxStartDraftMIDIPresets(handle C.uintptr_t) {
	d := desktopHandle(handle)
	if d.draft != nil {
		d.draftMIDI.start(*d.draft)
	}
}

//export msxDraftMIDIPresets
func msxDraftMIDIPresets(handle C.uintptr_t, query *C.char, font C.int) *C.char {
	return jsonResponse(desktopHandle(handle).draftMIDI.presets(C.GoString(query), int(font)))
}

//export msxSelectDraftMIDIPreview
func msxSelectDraftMIDIPreview(handle C.uintptr_t, rate, font, bank, program C.int) *C.char {
	d := &desktopHandle(handle).draftMIDI
	if d.ctx == nil || !d.result.opts.hasMIDI() {
		return qtError(errPreviewUnavailable)
	}
	return qtError(d.preview.selectFrom(d.ctx, d.result.opts, int(rate), int(font), int(bank), int(program)))
}

//export msxStopDraftMIDIPresets
func msxStopDraftMIDIPresets(handle C.uintptr_t) {
	desktopHandle(handle).draftMIDI.stop()
}
