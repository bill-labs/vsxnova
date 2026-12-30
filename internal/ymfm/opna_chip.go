package ymfm

const (
	OPNASampleClocks  = 48
	OPNARhythmROMSize = 8192
)

// OPNAClocked runs an OPNA chip at absolute YM2608 input clocks.
type OPNAClocked interface {
	// Advance emits digital FM/ADPCM left/right and separate analog SSG.
	Advance(cycle uint64, samples [][3]int32) int
	Write(port, value byte)
	Read(port byte) byte
	Deadline() uint64
	IRQ() bool
}
