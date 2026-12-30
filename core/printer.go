package msx

// PrinterPort accepts bytes strobed by the MSX parallel interface. Its
// methods are nonblocking; queued host work is owned by the receiver.
type PrinterPort interface {
	Ready() bool
	TryPrint(byte) bool
}

type parallelPrinter struct {
	port      PrinterPort
	data      byte
	strobeLow bool
}

func (m *Machine) SetPrinterPort(port PrinterPort) {
	m.printer = parallelPrinter{port: port}
}

func (p *parallelPrinter) status() byte {
	if p.port != nil && p.port.Ready() {
		return 0xfd // BUSY is bit 1; unused bits read high.
	}
	return 0xff
}

func (p *parallelPrinter) strobe(value byte) {
	low := value&1 == 0
	if low && !p.strobeLow && p.port != nil {
		p.port.TryPrint(p.data)
	}
	p.strobeLow = low
}
