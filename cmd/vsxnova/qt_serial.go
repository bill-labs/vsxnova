//go:build msxqt

package main

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"

	"go.one-one.info/vsxnova/internal/classnet"
	"go.bug.st/serial"
)

var qtLocalClassroomHub = fmt.Sprintf("127.0.0.1:%d", classnet.DefaultPort)

func (p qtProfile) classroomAdapter() bool {
	switch p.value("adapter") {
	case "rs232", "ym3802":
		return true
	}
	return false
}

func (p qtProfile) serialBackend() string {
	if p.classroomAdapter() {
		return p.value("classroom-backend")
	}
	if p.value("adapter") == "off" {
		return "off"
	}
	return p.value("serial-backend")
}

func (p qtProfile) serialDevice() string {
	if name := p.value("serial-port"); name != "manual" {
		return name
	}
	return p.value("serial-device")
}

// Only emit arguments from the active adapter and link. A profile may
// remember dormant settings when switching between wiring arrangements.
func (p qtProfile) serialSpec(escape, path func(string) string) string {
	value := p.value
	adapter := value("adapter")
	spec := "rs232"
	if p.classroomAdapter() {
		spec = "classnet,hw=" + adapter + ",role=" + value("role")
		if value("role") == "student" && value("classroom-station") != "" {
			spec += ",station=" + escape(value("classroom-station"))
		}
	}
	switch backend := p.serialBackend(); backend {
	case "websocket":
		if value("role") == "student" || value("classroom-hosting") == "external" {
			if addr := value("classroom-connect"); addr != "" {
				spec += ",connect=" + escape(addr)
			}
			if value("role") == "teacher" {
				if file := path("classroom-key"); file != "" {
					spec += ",teacher-key-file=" + file
				}
			}
		} else {
			for _, key := range []string{"listen", "hub"} {
				if arg := value("classroom-" + key); arg != "" {
					spec += "," + key + "=" + escape(arg)
				}
			}
		}
	case "tcp", "tcp-listen":
		spec += ",backend=" + backend
		if addr := value("serial-address"); addr != "" {
			spec += ",address=" + escape(addr)
		}
	case "unix", "unix-listen":
		spec += ",backend=" + backend
		if socket := path("serial-socket"); socket != "" {
			spec += ",address=" + socket
		}
	case "serial":
		spec += ",backend=serial"
		if device := p.serialDevice(); device != "" {
			spec += ",device=" + escape(device)
		}
		spec += ",baud=" + escape(value("serial-baud")) + ",format=" + escape(value("serial-format"))
	default:
		if backend != "off" {
			spec += ",backend=" + escape(backend)
		}
	}
	return spec
}

func (p qtProfile) serialFields(field func(group, key, label, picker string, choices ...string)) {
	v := p.value
	field("network", "adapter", "Serial interface", "", "off", "Off", "svi", "SVI-757 RS-232", "rs232", "Classroom RS-232", "ym3802", "Classroom YM3802")
	if v("adapter") == "off" {
		return
	}
	choices := []string{
		"off", "Disconnected",
		"loopback", "Loopback",
		"tcp", "TCP client", "tcp-listen", "TCP server",
		"unix", "Unix socket client", "unix-listen", "Unix socket server",
		"serial", "Physical serial port",
	}
	key := "serial-backend"
	if p.classroomAdapter() {
		field("network", "role", "Classroom role", "", "student", "Student", "teacher", "Teacher")
		key = "classroom-backend"
		choices = append([]string{"websocket", "Classroom hub (WebSocket)"}, choices...)
	}
	field("network", key, "Serial connection", "", choices...)
	if p.classroomAdapter() && v("role") == "student" {
		label := "Station (blank for automatic, or 1–15)"
		if p.serialBackend() != "websocket" {
			label = "Station (blank for random, or 1–15)"
		}
		field("network", "classroom-station", label, "")
	}
	switch p.serialBackend() {
	case "tcp":
		field("network", "serial-address", "Connect to (host:port)", "")
	case "tcp-listen":
		field("network", "serial-address", "Listen on (host:port)", "")
	case "unix", "unix-listen":
		field("network", "serial-socket", "Unix socket path", "")
	case "serial":
		ports := qtHostSerialPorts()
		available := []string{"manual", "Enter manually"}
		if saved := v("serial-port"); saved != "manual" && !slices.Contains(ports, saved) {
			ports = append(ports, saved)
		}
		for _, port := range ports {
			available = append(available, port, port)
		}
		field("network", "serial-port", "Host serial port", "", available...)
		if v("serial-port") == "manual" {
			field("network", "serial-device", "Port name or device path", "")
		}
		field("network", "serial-baud", "Baud rate", "")
		var formats []string
		for _, f := range []string{"8N1", "8N2", "8E1", "8O1", "8E2", "8O2", "7N1", "7N2", "7E1", "7O1", "7E2", "7O2"} {
			formats = append(formats, f, f)
		}
		field("network", "serial-format", "Frame format", "", formats...)
	case "websocket":
		if v("role") == "teacher" {
			field("network", "classroom-hosting", "Classroom hub", "", "embedded", "Built-in hub", "external", "External hub")
		}
		if v("role") == "student" || v("classroom-hosting") == "external" {
			field("network", "classroom-connect", "Hub address (host:port or URL)", "")
			if v("role") == "teacher" {
				field("network", "classroom-key", "Teacher key file", "file")
			}
		} else {
			field("network", "classroom-listen", "Listen on (host:port)", "")
			field("network", "classroom-hub", "Hub name", "")
		}
	}
}

// Listing fields must not open the machine's serial port. Enumerate Unix
// device names directly: probing a UART can pulse its modem lines.
func qtHostSerialPorts() []string {
	if runtime.GOOS == "windows" {
		ports, _ := serial.GetPortsList()
		return ports
	}
	var ports []string
	for _, pattern := range []string{"/dev/ttyS[0-9]*", "/dev/ttyUSB*", "/dev/ttyACM*", "/dev/ttyAMA*", "/dev/rfcomm*", "/dev/cu.*", "/dev/cuaU*", "/dev/serial/by-id/*"} {
		found, _ := filepath.Glob(pattern)
		ports = append(ports, found...)
	}
	return ports
}
