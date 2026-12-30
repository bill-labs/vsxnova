// Package ymfm connects Yamaha synthesis cores to the emulator's clocks and bus.
package ymfm

const OPMSampleTicks = 16 * 64

type OPM interface {
	// Advance writes one stereo frame per native sample boundary crossed.
	Advance(tick uint64, samples [][2]int16) int
	Write(address, value byte)
	Status() byte
	Deadline() uint64
	IRQ() bool
}
