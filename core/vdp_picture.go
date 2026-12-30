package msx

import "bytes"

// A complete field can be decoded once and reused. Partial raster writes
// invalidate that parity immediately. Keep an exact VRAM snapshot, including
// for clients that write the backing array directly.
type vdpFieldPicture struct {
	state       vdpPictureState
	vram        [VRAMSize]byte
	serial      uint64
	valid       bool
	progressive bool
}

type vdpPictureState struct {
	registers         [14]byte
	palette           [16]uint32
	scroll            [4]byte
	mode              byte
	textTiming, blink bool
	top, lines        int32
	left              int
}

func (v *VDP) pictureState() vdpPictureState {
	return vdpPictureState{
		registers: [14]byte(v.Registers[:14]),
		palette:   v.Palette,
		scroll:    [4]byte{v.Registers[23], v.Registers[25], v.Registers[26], v.Registers[27]},
		mode:      v.Mode, textTiming: v.TextTimed, blink: v.flags&blinkOn != 0,
		top: v.displayTop(), lines: v.imageLines(), left: v.lineLeft(),
	}
}

func (p *vdpFieldPicture) matches(state vdpPictureState, vram []byte) bool {
	return p.valid && p.state == state && bytes.Equal(p.vram[:], vram)
}

func (d *vdpDisplay) storePicture(field int, state vdpPictureState, vram []byte) {
	picture := &d.pictures[field]
	other := &d.pictures[field^1]
	if other.matches(state, vram) {
		picture.serial = other.serial
	} else {
		d.pictureSerial++
		picture.serial = d.pictureSerial
	}
	picture.state = state
	copy(picture.vram[:], vram)
	picture.valid, picture.progressive = true, true
	for row := field; row < renderHeight; row += 2 {
		if d.lines[row].flags&lineInterlace != 0 {
			picture.progressive = false
			break
		}
	}
}

func (d *vdpDisplay) alreadyPresented(field int) bool {
	current := &d.pictures[field]
	if !current.valid {
		return false
	}
	if d.presentedPictures[field] == current.serial {
		return true
	}
	previous := &d.pictures[field^1]
	// With alternate-page selection, opposite fields may use different
	// parts of the same VRAM. A progressive pair must also cover both rows.
	return current.progressive && previous.progressive && previous.valid &&
		current.state.registers[9]&4 == 0 && previous.serial == current.serial &&
		d.presentedPictures[field^1] == current.serial
}
