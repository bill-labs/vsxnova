package msx

import "go.one-one.info/ukc"

const (
	msxKeyShift = iota + 48
	msxKeyControl
	msxKeyGraph
	msxKeyCaps
	msxKeyRus
	msxKeyF1
	msxKeyF2
	msxKeyF3
	msxKeyF4
	msxKeyF5
	msxKeyEscape
	msxKeyTab
	msxKeyStop
	msxKeyBackspace
	msxKeySelect
	msxKeyEnter
	msxKeySpace
	msxKeyHome
	msxKeyInsert
	msxKeyDelete
	msxKeyLeft
	msxKeyUp
	msxKeyDown
	msxKeyRight
)

const (
	msxKeyNone        uint16 = 0xffff
	msxKeyShiftToggle uint16 = 0x8000
	keyboardRows             = 12
	machineRows              = 11
)

// KeyboardCharacterBinding describes the existing host-to-physical-matrix
// wiring. Language adapters compile character tables for these same switches.
type KeyboardCharacterBinding struct {
	Host        ukc.UKC
	HostShift   bool
	Index       byte
	MatrixShift bool
}

func KeyboardCharacterBindings(layout KeyboardLayout) []KeyboardCharacterBinding {
	var bindings []KeyboardCharacterBinding
	for key := ukc.UKC(0); key < 0x100; key++ {
		if matrixHostLabel(key) == 0 {
			continue
		}
		for _, shift := range []bool{false, true} {
			mapped := layout.binding(key, shift)
			if index := mapped & 0xff; index < 48 {
				bindings = append(bindings, KeyboardCharacterBinding{key, shift, byte(index), shift != (mapped&msxKeyShiftToggle != 0)})
			}
		}
	}
	return bindings
}

type keyboardKeys [8]uint32

func (keys *keyboardKeys) has(code ukc.UKC) bool {
	return keys[code>>5]&(1<<(code&31)) != 0
}

func (keys *keyboardKeys) set(code ukc.UKC, pressed bool) {
	if pressed {
		keys[code>>5] |= 1 << (code & 31)
	} else {
		keys[code>>5] &^= 1 << (code & 31)
	}
}

// Keyboard owns both the latest host state and the transitions admitted to
// the guest. The latter can run behind briefly to expose a complete short tap.
type Keyboard struct {
	layout      KeyboardLayout
	physical    keyboardKeys
	chosen      [256]byte
	admitted    [256]byte
	visible     keyboardKeys
	withShift   keyboardKeys
	shiftKeys   keyboardKeys
	withControl keyboardKeys
	controlKeys keyboardKeys
	queue       ukc.Queue
	overflow    bool

	held  [256]ukc.UKC // ordered by press, oldest first
	count int

	matrix   [keyboardRows]byte
	contacts [256]digitalContact
	resumeAt uint64
	dirty    bool
}

func (k *Keyboard) Reset() {
	*k = Keyboard{layout: k.layout, matrix: idleKeyboardMatrix()}
}

func (k *Keyboard) enqueue(event ukc.UKC) {
	k.enqueueBinding(event, 0)
}

// A binding override uses the high byte of the queued key code. The low
// byte still identifies the physical press and its eventual release.
const (
	characterBinding = 0x80
	characterShift   = 0x40
)

func (k *Keyboard) enqueueBinding(event ukc.UKC, binding byte) {
	code := event.Code()
	if !event.IsRaw() || code == 0 || code >= 0x100 {
		return
	}
	pressed := !event.Released()
	if k.physical.has(code) == pressed {
		return
	}
	k.physical.set(code, pressed)
	if pressed {
		k.chosen[code] = binding
		event |= ukc.UKC(binding) << 8
		if isPhysicalShift(code) {
			k.shiftKeys = k.physical
		}
		if k.hostShift() {
			event |= ukc.ModShift
		} else {
			k.shiftKeys.set(code, false)
		}
		if isPhysicalControl(code) {
			k.controlKeys = k.physical
		}
		if k.hostControl() {
			event |= ukc.ModCtrl
		} else {
			k.controlKeys.set(code, false)
		}
	}
	before := k.queue.Len()
	k.queue.Push(event)
	k.dirty = true
	k.overflow = k.overflow || k.queue.Len() == before
}

func isPhysicalShift(code ukc.UKC) bool {
	return code == ukc.KeyShiftLeft || code == ukc.KeyShiftRight
}

func (k *Keyboard) hostShift() bool {
	return k.physical.has(ukc.KeyShiftLeft) || k.physical.has(ukc.KeyShiftRight)
}

func isPhysicalControl(code ukc.UKC) bool {
	return code == ukc.KeyControlLeft || code == ukc.KeyControlRight
}

func (k *Keyboard) hostControl() bool {
	return k.physical.has(ukc.KeyControlLeft) || k.physical.has(ukc.KeyControlRight)
}

func (k *Keyboard) overlappedControl(code ukc.UKC) bool {
	return k.withControl.has(code) || k.controlKeys.has(code)
}

func (k *Keyboard) shiftHeld() bool {
	for _, code := range k.held[:k.count] {
		if isPhysicalShift(code) {
			return true
		}
	}
	return false
}

func (k *Keyboard) apply(code ukc.UKC, pressed bool) {
	if pressed {
		k.held[k.count] = code
		k.count++
		return
	}
	for i, held := range k.held[:k.count] {
		if held == code {
			copy(k.held[i:], k.held[i+1:k.count])
			k.count--
			return
		}
	}
}

func idleKeyboardMatrix() (matrix [keyboardRows]byte) {
	for row := range matrix {
		matrix[row] = 0xff
	}
	return matrix
}

func isModifierContact(mapped uint16) bool {
	return mapped&0xff >= msxKeyShift && mapped&0xff <= msxKeyRus
}

func (k *Keyboard) snapshot() ([keyboardRows]byte, keyboardKeys) {
	matrix := idleKeyboardMatrix()
	var visible keyboardKeys
	physicalShift := k.shiftHeld()
	shiftPulse := physicalShift && !k.hostShift()
	shift, decided := physicalShift, false
	controlDown := k.contacts[ukc.KeyControlLeft].down || k.contacts[ukc.KeyControlRight].down
	controlPulse := controlDown && !k.hostControl()
	if controlPulse && physicalShift && !shiftPulse {
		// A real Shift arriving after Ctrl's release takes effect on its
		// own. Preserve Ctrl only when a live Shift actually overlapped it.
		controlDown = (k.physical.has(ukc.KeyShiftLeft) && k.overlappedControl(ukc.KeyShiftLeft)) ||
			(k.physical.has(ukc.KeyShiftRight) && k.overlappedControl(ukc.KeyShiftRight))
	}
	control, controlDecided := controlDown, false
	// A still-held visible chord gets first choice of the shared modifier pins.
	// Otherwise use press order, including for keys admitted in one batch.
	for _, previouslyVisible := range [...]bool{true, false} {
		for _, code := range k.held[:k.count] {
			if k.visible.has(code) != previouslyVisible || isPhysicalShift(code) || isPhysicalControl(code) {
				continue
			}
			// A retained physical Shift tap can finish the chord it was
			// pressed with. Keys pressed after its release keep their layer.
			keyShift := physicalShift && (!shiftPulse || k.withShift.has(code) || k.shiftKeys.has(code))
			mapped := k.layout.binding(code, keyShift)
			if binding := k.admitted[code]; binding != 0 {
				mapped = uint16(binding & 0x3f)
				keyShift = binding&characterShift != 0
			}
			if mapped == msxKeyNone {
				continue
			}
			// An extended Ctrl tap may only modify keys it overlapped on
			// the host. A real, still-held Ctrl is the ordinary matrix pin.
			keyControl := controlDown && (!controlPulse || k.overlappedControl(code))
			if controlDecided && control != keyControl {
				continue
			}
			if !isModifierContact(mapped) {
				needsShift := keyShift != (mapped&msxKeyShiftToggle != 0)
				if decided && shift != needsShift {
					continue
				}
				shift, decided = needsShift, true
			}
			control, controlDecided = keyControl, true
			key := mapped & 0xff
			matrix[key>>3] &^= 1 << (key & 7)
			visible.set(code, true)
		}
	}
	if shift {
		matrix[msxKeyShift>>3] &^= 1 << (msxKeyShift & 7)
		for _, code := range k.held[:k.count] {
			if isPhysicalShift(code) {
				visible.set(code, true)
			}
		}
	}
	if control {
		matrix[msxKeyControl>>3] &^= 1 << (msxKeyControl & 7)
		for _, code := range [...]ukc.UKC{ukc.KeyControlLeft, ukc.KeyControlRight} {
			if k.contacts[code].down {
				visible.set(code, true)
			}
		}
	}
	return matrix, visible
}

func (k *Keyboard) recoverInput() {
	// The queue lost history, so recover levels from the latest host state.
	// Keep the press order of switches whose state is already known.
	var kept keyboardKeys
	held := k.held[:0]
	for _, code := range k.held[:k.count] {
		if k.physical.has(code) {
			held = append(held, code)
			kept.set(code, true)
		}
	}
	for code := ukc.UKC(1); code < 0x100; code++ {
		if k.physical.has(code) && !kept.has(code) {
			held = append(held, code)
		}
	}
	k.count = len(held)
	k.queue.Reset()
	k.resumeAt, k.overflow, k.dirty = 0, false, false
	k.contacts = [256]digitalContact{}
	k.withShift, k.shiftKeys = keyboardKeys{}, keyboardKeys{}
	k.withControl, k.controlKeys = keyboardKeys{}, keyboardKeys{}
	for _, code := range held {
		k.admitted[code] = k.chosen[code]
		k.contacts[code].down = true
		k.withShift.set(code, k.hostShift())
		k.withControl.set(code, k.hostControl())
	}
	k.matrix, k.visible = k.snapshot()
}

func oppositeArrow(code ukc.UKC) ukc.UKC {
	switch code {
	case ukc.KeyArrowLeft:
		return ukc.KeyArrowRight
	case ukc.KeyArrowRight:
		return ukc.KeyArrowLeft
	case ukc.KeyArrowUp:
		return ukc.KeyArrowDown
	case ukc.KeyArrowDown:
		return ukc.KeyArrowUp
	default:
		return ukc.Null
	}
}

// advance runs on the machine lane before admitting the next CPU budget.
// Leave only blocked edges in the queue, while admitting unrelated input.
func (k *Keyboard) advance(now, period uint64) {
	if k.overflow {
		k.recoverInput()
		return
	}
	if !k.dirty && (k.resumeAt == 0 || now < k.resumeAt) {
		return
	}
	k.dirty, k.resumeAt = false, 0
	var waiting ukc.Queue
	var blocked keyboardKeys
	var precedingTap uint64
	for {
		event, ok := k.queue.Pop()
		if !ok {
			break
		}
		code, down := event.Code()&0xff, !event.Released()
		if blocked.has(code) {
			waiting.Push(event)
			continue
		}

		contact := &k.contacts[code]
		hold := period
		other := oppositeArrow(code)
		if other != ukc.Null {
			opposite := &k.contacts[other]
			if !down && k.physical.has(other) {
				// A reversal supersedes the old pulse. A repeated tap in
				// the same direction still needs a visible neutral interval.
				contact.until = 0
				if contact.down && !opposite.down {
					opposite.until = 0
				}
			} else if down && opposite.down && blocked.has(other) && !k.physical.has(other) {
				// The outgoing direction may have a pending minimum pulse.
				*opposite = digitalContact{}
				contact.until = 0
				k.apply(other, false)
			}
		}
		if isPhysicalShift(code) || isModifierContact(k.layout.binding(code, false)) {
			// A short chord keeps the modifiers that were present when it
			// was pressed, and a modifier can itself be a game button.
			if !down {
				contact.until = max(contact.until, precedingTap)
				if !isPhysicalControl(code) {
					hold = 0
				}
			}
		} else if down && other == ukc.Null && !k.physical.has(code) {
			// Preserve the order of completed taps without delaying a key
			// that is still physically held, such as a direction change.
			contact.until = max(contact.until, precedingTap)
		}
		if !down && contact.down && now < contact.until {
			if _, visible := k.snapshot(); !visible.has(code) {
				contact.until = 0
			}
		}
		wasDown := contact.down
		if !contact.change(down, now, hold) {
			waiting.Push(event)
			blocked.set(code, true)
			k.resumeAt = earlierInputDeadline(k.resumeAt, contact.until)
			if !down && other == ukc.Null {
				precedingTap = max(precedingTap, contact.until)
			}
			continue
		}
		if wasDown != down {
			k.admitted[code] = byte(event.Code() >> 8)
			k.withShift.set(code, down && event&ukc.ModShift != 0)
			k.withControl.set(code, down && event&ukc.ModCtrl != 0)
			k.apply(code, down)
		}
	}
	k.queue = waiting
	k.matrix, k.visible = k.snapshot()
}

// KeyboardIndicators reports the active-low lamp outputs and the live
// CODE/KANA/RUS contact. Guest writes to the ports are visible here.
func (m *Machine) KeyboardIndicators() (caps, language, code bool) {
	return m.PPI.Read(PPIPortC, 0xff)&0x40 == 0,
		m.PSG.Pins(1)&0x80 == 0,
		m.Keyboard.Row(msxKeyRus>>3)&(1<<(msxKeyRus&7)) == 0
}

func (k *Keyboard) ReadRow(row byte, _ bool) byte {
	if row >= machineRows {
		return 0xff
	}
	return k.matrix[row]
}

func (k *Keyboard) Row(row byte) byte {
	if row >= keyboardRows {
		return 0xff
	}
	return k.matrix[row]
}
