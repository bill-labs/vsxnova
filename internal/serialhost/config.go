package serialhost

import (
	"net"
	"strconv"

	"go.one-one.info/vsxnova/internal/localize"
	"go.bug.st/serial"
)

// DefaultBaud is the initial host rate. The guest programs its UART separately.
func DefaultBaud(adapter string) int {
	if adapter == "ym3802" {
		return 31250
	}
	return 9600
}

type Config struct {
	Backend string
	Address string
	Device  string
	Baud    int
	Format  string
}

func (cfg Config) mode() (serial.Mode, error) {
	mode := serial.Mode{BaudRate: cfg.Baud}
	if cfg.Baud < 1 || cfg.Baud > 4000000 {
		return mode, localize.New("serial baud must be 1..4000000")
	}
	if len(cfg.Format) != 3 {
		return mode, localize.New("serial format must specify data bits, parity and stop bits, e.g. 8N1")
	}
	mode.DataBits = int(cfg.Format[0]) - '0'
	if mode.DataBits < 5 || mode.DataBits > 8 {
		return mode, localize.New("serial data bits must be 5..8")
	}
	switch cfg.Format[1] {
	case 'N':
		mode.Parity = serial.NoParity
	case 'O':
		mode.Parity = serial.OddParity
	case 'E':
		mode.Parity = serial.EvenParity
	default:
		return mode, localize.New("serial parity must be N, O or E")
	}
	switch cfg.Format[2] {
	case '1':
		mode.StopBits = serial.OneStopBit
	case '2':
		mode.StopBits = serial.TwoStopBits
	default:
		return mode, localize.New("serial stop bits must be 1 or 2")
	}
	return mode, nil
}

func (cfg Config) Validate() error {
	if cfg.Backend != "serial" && (cfg.Device != "" || cfg.Baud != 0 || cfg.Format != "") {
		return localize.New("device, baud and format require backend=serial")
	}
	switch cfg.Backend {
	case "", "loopback", "serial":
		if cfg.Address != "" {
			return localize.New("address requires a socket backend")
		}
		if cfg.Backend == "serial" {
			if cfg.Device == "" {
				return localize.New("Select a host serial port or enter its name or device path.")
			}
			_, err := cfg.mode()
			return err
		}
	case "tcp", "tcp-listen":
		host, port, err := net.SplitHostPort(cfg.Address)
		n, parseErr := strconv.Atoi(port)
		if err != nil || host == "" || parseErr != nil || n < 1 || n > 65535 {
			return localize.New("Enter a TCP address as host:port. The port must be between 1 and 65535.")
		}
	case "unix", "unix-listen":
		if cfg.Address == "" {
			return localize.New("Enter a Unix socket path.")
		}
	default:
		return localize.Errorf("unknown serial backend %q", cfg.Backend)
	}
	return nil
}
