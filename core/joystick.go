package msx

import "go.one-one.info/ukc"

type JoystickSource uint8

const (
	JoystickNone JoystickSource = iota
	JoystickKeypad
	JoystickGamepad
	JoystickMouse
)

const (
	JoystickUp byte = 1 << iota
	JoystickDown
	JoystickLeft
	JoystickRight
	JoystickTriggerA
	JoystickTriggerB
)

const (
	psgCommon1 = 0x10
	psgCommon2 = 0x20
	psgSelect  = 0x40
	psgUnwired = 0xc0
)

var joystickKeys = [...]struct {
	key  ukc.UKC
	line byte
}{
	{ukc.KeyNumpad8, JoystickUp},
	{ukc.KeyNumpad2, JoystickDown},
	{ukc.KeyNumpad4, JoystickLeft},
	{ukc.KeyNumpad6, JoystickRight},
	{ukc.KeyNumpad0, JoystickTriggerA},
	{ukc.KeyNumpad5, JoystickTriggerA},
	{ukc.KeyNumpadDecimal, JoystickTriggerB},
}

// Joystick is one seven-pin switch connector. Lines returns the active-low
// values physically present at its six switch terminals.
type Joystick struct {
	source JoystickSource
	held   byte
	input  portContacts
}

func (j *Joystick) Reset(source JoystickSource) {
	*j = Joystick{source: source}
}

func (j *Joystick) Source() JoystickSource { return j.source }

func (j *Joystick) SetSource(source JoystickSource) {
	j.Reset(source)
}

func (j *Joystick) Feed(event ukc.UKC) bool {
	if j.source != JoystickKeypad || !event.IsRaw() {
		return false
	}
	for index, binding := range joystickKeys {
		if event.Code() != binding.key {
			continue
		}
		if event.Released() {
			j.held &^= 1 << index
		} else {
			j.held |= 1 << index
		}
		var closed byte
		for i, key := range joystickKeys {
			if j.held&(1<<i) != 0 {
				closed |= key.line
			}
		}
		j.input.feed(closed)
		return true
	}
	return false
}

// SetGamepad sets closed switch lines in the natural active-high host form.
func (j *Joystick) SetGamepad(closed byte) {
	if j.source == JoystickGamepad {
		j.input.reset(closed & 0x3f)
	}
}

func (j *Joystick) ReleaseAll() { j.Reset(j.source) }
func (j *Joystick) Lines() byte { return ^j.input.closed }

func joystickPortA(connectors *[2]Joystick, portB byte) byte {
	selected := 0
	common := byte(psgCommon1)
	if portB&psgSelect != 0 {
		selected, common = 1, psgCommon2
	}
	lines := byte(0x3f)
	if portB&common == 0 {
		lines = connectors[selected].Lines() & 0x3f
	}
	return lines | psgUnwired
}
