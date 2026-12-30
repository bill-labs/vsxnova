//go:build msxqt

package main

import (
	"context"
	"sync"
	"unsafe"

	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/midihost"
	"go.one-one.info/vsxnova/internal/midihost/receiver"
	"go.one-one.info/pcm"
)

type qtPreviewSource struct {
	rate uint32
	path string
	munt receiver.MuntROMs
}

type qtPreviewRequest struct {
	source        qtPreviewSource
	bank, program int
	mix           fluidMix
}

type qtPreviewVoice struct {
	source qtPreviewSource
	fluid  *midihost.Engine
	fontID uint32
	munt   receiver.Synth
	mix    fluidMix
	frames uint64
}

func openQtPreviewVoice(ctx context.Context, source qtPreviewSource) (_ *qtPreviewVoice, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	voice := &qtPreviewVoice{source: source}
	if source.munt.Control != "" {
		voice.munt, err = receiver.NewMunt(ctx, source.rate, source.munt)
		return voice, err
	}
	voice.fluid, err = midihost.NewWithBankSelect(source.rate, uint32(midihost.DefaultQuality().Polyphony), midihost.BankSelectGS)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			voice.close()
		}
	}()
	// Audition only the chosen file. Its bank numbering starts at the
	// original SoundFont bank, before the running machine's stack offset.
	voice.fontID, err = voice.fluid.LoadSoundFontFile(source.path, 0)
	if err != nil {
		return nil, localize.Errorf("SoundFont %q: %w", source.path, err)
	}
	voice.mix = (options{}).fluidMix()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return voice, nil
}

func (v *qtPreviewVoice) close() {
	if v == nil {
		return
	}
	if v.fluid != nil {
		_ = v.fluid.Close()
	}
	if v.munt != nil {
		_ = v.munt.Close()
	}
}

func (v *qtPreviewVoice) send(status, first, second byte) error {
	if v.fluid != nil {
		event := midihost.Event{Time: ^uint64(0), Message: uint32(status) | uint32(first)<<8 | uint32(second)<<16}
		return v.fluid.Send([]midihost.Event{event})
	}
	at := pcm.MulDiv64(v.frames, 10_000_000, uint64(v.source.rate))
	if err := v.munt.WriteMIDI(at, status); err != nil {
		return err
	}
	if err := v.munt.WriteMIDI(at, first); err != nil || status&0xf0 == 0xc0 {
		return err
	}
	return v.munt.WriteMIDI(at, second)
}

func (v *qtPreviewVoice) selectProgram(bank, program int) error {
	if v.fluid != nil {
		if err := v.send(0xb0, 120, 0); err != nil {
			return err
		}
		if err := v.fluid.Render(nil); err != nil {
			return err
		}
		return v.fluid.SelectProgram(0, v.fontID, uint32(bank), uint32(program))
	}
	// The Roland ROM factory assignment receives the first melodic part on channel 2.
	if err := v.send(0xb1, 124, 0); err != nil {
		return err
	}
	return v.send(0xc1, byte(program), 0)
}

func (v *qtPreviewVoice) note(note, velocity byte) error {
	channel := byte(0)
	if v.fluid == nil {
		channel = 1
	}
	if velocity == 0 {
		return v.send(0x80|channel, note, 0)
	}
	return v.send(0x90|channel, note, velocity)
}

func (v *qtPreviewVoice) render(samples []float32) error {
	if v.fluid != nil {
		status, err := v.fluid.RenderWithEventStatus(samples)
		if err == nil && status != 0 {
			err = status
		}
		return err
	}
	if err := v.munt.Render(samples); err != nil {
		return err
	}
	v.frames += uint64(len(samples) / 2)
	return nil
}

// Preview owns a separate audio clock and receiver. One worker loads and
// destroys engines. The mutex protects the current engine from audio reads
// while it is being detached or its program is being changed.
type qtMIDIPreview struct {
	mu             sync.Mutex
	desired        *qtPreviewRequest
	ctx            context.Context
	sourceRevision uint64
	voice, retired *qtPreviewVoice
	worker         bool
	err            error
	held           [128]byte
}

func (p *qtMIDIPreview) selectFrom(ctx context.Context, opts options, rate, font, bank, program int) error {
	if rate <= 0 || rate > 192_000 || program < 0 || program > 127 {
		return localize.New("Invalid preview sample rate or MIDI program.")
	}
	request := qtPreviewRequest{source: qtPreviewSource{rate: uint32(rate), munt: opts.muntROMs},
		bank: bank, program: program, mix: opts.fluidMix()}
	if opts.muntROMs.Control == "" {
		if font < 0 || font >= len(opts.soundFonts) {
			return localize.New("The selected SoundFont is unavailable.")
		}
		spec := opts.soundFonts[font]
		request.source.path = spec.Path
		request.bank -= spec.BankOffset
		if request.bank < 0 || request.bank > midihost.MaxMIDIBank {
			return localize.New("The selected preset is outside the SoundFont bank range.")
		}
	}
	p.selectPreset(ctx, request)
	return nil
}

func (p *qtMIDIPreview) selectPreset(ctx context.Context, request qtPreviewRequest) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.desired != nil && *p.desired == request && p.err == nil {
		return
	}
	if p.desired == nil || p.desired.source != request.source {
		p.sourceRevision++
	}
	p.desired, p.err = &request, nil
	p.ctx = ctx
	clear(p.held[:])
	if p.voice != nil && p.voice.source == request.source {
		p.apply()
		return
	}
	p.retireVoice()
	p.startWorker()
}

func (p *qtMIDIPreview) retireVoice() {
	if p.voice != nil {
		// The worker closes this engine before it can publish another one.
		p.retired, p.voice = p.voice, nil
	}
}

func (p *qtMIDIPreview) startWorker() {
	if !p.worker {
		p.worker = true
		go p.load()
	}
}

func (p *qtMIDIPreview) load() {
	for {
		p.mu.Lock()
		if p.retired != nil {
			retired := p.retired
			p.retired = nil
			p.mu.Unlock()
			retired.close()
			continue
		}
		if p.desired == nil || p.voice != nil || p.err != nil {
			p.worker = false
			p.mu.Unlock()
			return
		}
		source, revision, ctx := p.desired.source, p.sourceRevision, p.ctx
		p.mu.Unlock()
		voice, err := openQtPreviewVoice(ctx, source)
		p.mu.Lock()
		if p.desired != nil && p.sourceRevision == revision {
			p.err = err
			if err == nil {
				p.voice = voice
				p.apply()
				p.playHeldNotes()
				voice = nil
			}
		}
		p.mu.Unlock()
		voice.close()
	}
}

func (p *qtMIDIPreview) playHeldNotes() {
	for note, velocity := range p.held {
		if velocity != 0 && p.err == nil {
			p.err = p.voice.note(byte(note), velocity)
		}
	}
}

func (p *qtMIDIPreview) apply() {
	v, request := p.voice, p.desired
	if v.fluid != nil {
		mix := request.mix
		if err := configureFluidSynth(v.fluid, v.mix, &mix); err != nil {
			p.err = err
			return
		}
		v.mix = mix
	}
	p.err = v.selectProgram(request.bank, request.program)
}

func (p *qtMIDIPreview) updateMix(mix fluidMix) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.desired == nil {
		return
	}
	p.desired.mix = mix
	if p.voice != nil && p.voice.fluid != nil && p.err == nil {
		p.err = configureFluidSynth(p.voice.fluid, p.voice.mix, &mix)
		p.voice.mix = mix
	}
}

func (p *qtMIDIPreview) status() (bool, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.voice != nil && p.err == nil, p.voice == nil && p.desired != nil && p.err == nil, p.err
}

func (p *qtMIDIPreview) note(note, velocity byte) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.desired == nil || p.err != nil {
		return false
	}
	if (velocity != 0) == (p.held[note] != 0) {
		return true
	}
	if p.voice != nil {
		p.err = p.voice.note(note, velocity)
	}
	if p.err == nil {
		p.held[note] = velocity
	}
	return p.err == nil
}

func (p *qtMIDIPreview) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for note, velocity := range p.held {
		if velocity != 0 && p.voice != nil && p.err == nil {
			p.err = p.voice.note(byte(note), 0)
		}
	}
	clear(p.held[:])
}

func (p *qtMIDIPreview) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sourceRevision++
	p.desired, p.ctx, p.err = nil, nil, nil
	clear(p.held[:])
	p.retireVoice()
	if p.retired != nil {
		p.startWorker()
	}
}

func (p *qtMIDIPreview) read(dst unsafe.Pointer, frames int, signed16 bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	render := func(samples []float32) {
		if p.voice == nil || p.err != nil {
			clear(samples)
			return
		}
		if p.err = p.voice.render(samples); p.err != nil {
			clear(samples)
		}
	}
	if !signed16 {
		render(unsafe.Slice((*float32)(dst), 2*frames))
		return
	}
	out := unsafe.Slice((*int16)(dst), 2*frames)
	var scratch [512]float32
	for len(out) > 0 {
		samples := scratch[:min(len(out), len(scratch))]
		render(samples)
		for i, value := range samples {
			out[i] = stereoSampleS16(value)
		}
		out = out[len(samples):]
	}
}

var errPreviewUnavailable = localize.New("The machine has no active MIDI synthesizer.")
