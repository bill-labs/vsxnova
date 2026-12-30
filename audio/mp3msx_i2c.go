package audio

import sn "go.one-one.info/sn-go"

// The PCA9564 exposes the status and interrupt-ready bits between each byte of
// a transaction. Sunrise puts its two TDA8425s at the same slave address.
type mp3I2C struct {
	status, data, ownAddress, control byte
	register                          byte
	expectRegister                    bool
	mixers                            [2]mp3Mixer
}

type mp3Mixer struct {
	regs [9]byte
	gain [2]float64
}

func (c *mp3I2C) reset() {
	*c = mp3I2C{status: 0xf8}
	for i := range c.mixers {
		c.mixers[i].set(0, 0x3c)
		c.mixers[i].set(1, 0x3c)
		c.mixers[i].regs[2], c.mixers[i].regs[3] = 6, 6
		c.mixers[i].regs[8] = 0x2e
	}
}

func (c *mp3I2C) read(port byte) byte {
	switch port {
	case 0x24:
		return c.status
	case 0x25:
		return c.data
	case 0x26:
		return c.ownAddress
	default:
		return c.control
	}
}

func (c *mp3I2C) write(port, value byte, aux bool) {
	switch port {
	case 0x25:
		c.data = value
	case 0x26:
		c.ownAddress = value
	case 0x27:
		c.control = value &^ 8
		switch {
		case value&0x40 == 0, value&0x10 != 0:
			c.status = 0xf8
		case value&0x20 != 0:
			repeated := c.status != 0xf8
			c.status = 0x08
			if repeated {
				c.status = 0x10
			}
		case c.status == 0x08 || c.status == 0x10:
			c.status = 0x20
			if c.data == 0x82 {
				c.status, c.expectRegister = 0x18, true
			}
		case c.status == 0x18 || c.status == 0x28:
			if c.expectRegister {
				c.register, c.expectRegister = c.data, false
			} else {
				index := 0
				if aux {
					index = 1
				}
				c.mixers[index].set(c.register, c.data)
				c.register++
			}
			c.status = 0x28
		}
		if value&0x40 != 0 {
			c.control |= 8
		}
	}
}

// TDA8425 volume extends from -64 to +6 dB in 2 dB steps.
var mp3MixerGain = func() (gain [64]float64) {
	for code := 0x1c; code < len(gain); code++ {
		gain[code] = sn.FloatPow(10, float64(code-0x3c)/10)
	}
	return
}()

func (m *mp3Mixer) set(reg, value byte) {
	if int(reg) >= len(m.regs) {
		return
	}
	m.regs[reg] = value
	if reg < 2 {
		m.gain[reg] = mp3MixerGain[value&63]
	}
}

func (c *mp3I2C) sample(left, right float32) (float32, float32) {
	m := &c.mixers[0]
	mode := m.regs[8]
	if mode&0x20 != 0 {
		return 0, 0
	}
	if mode&0x18 == 0 {
		left = (left + right) * 0.5
		right = left
	}
	// TDA8425 amplifies the analog DAC output. Its +6 dB setting can
	// exceed the decoder's full scale without saturating the amplifier.
	return float32(float64(left) * m.gain[0]), float32(float64(right) * m.gain[1])
}
