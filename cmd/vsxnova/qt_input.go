//go:build msxqt

package main

import (
	"io"
	"regexp"
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

type qtPorts [2]string

var qtPortKeys = [...]string{"port-1", "port-2"}
var qtControllerID = regexp.MustCompile(`^sdl:[0-9a-f]{32}:(none|[0-9a-f]{64}):[1-9][0-9]*$`)

func qtCLIPorts(mouse int) qtPorts {
	ports := qtPorts{"auto", "auto"}
	if mouse == 1 || mouse == 2 {
		ports[mouse-1] = "mouse"
	}
	return ports
}

func (p qtProfile) inputPorts() qtPorts {
	ports := qtCLIPorts(0)
	switch p.Values["mouse"] {
	case "1":
		ports[0] = "mouse"
	case "2":
		ports[1] = "mouse"
	}
	for port, key := range qtPortKeys {
		if value := p.Values[key]; value != "" {
			ports[port] = value
		}
	}
	return ports
}

func validQtPort(value string) bool {
	switch value {
	case "auto", "off", "keypad", "mouse":
		return true
	}
	return qtControllerID.MatchString(value)
}

func (p qtProfile) launchOptions(locale string) (options, qtPorts, error) {
	ports := p.inputPorts()
	for _, value := range ports {
		if !validQtPort(value) {
			return options{}, ports, localize.New("Invalid device for an MSX input port.")
		}
	}
	if ports[0] == ports[1] && ports[0] != "auto" && ports[0] != "off" {
		return options{}, ports, localize.New("Assign each input device to only one MSX port.")
	}
	if p.classroomAdapter() && p.serialBackend() == "websocket" && p.value("role") == "teacher" &&
		p.value("classroom-hosting") == "external" && p.value("classroom-connect") == "" {
		return options{}, ports, localize.New("External classroom hub needs an address.")
	}
	opts, err := parseOptions(p.arguments(locale), io.Discard)
	if err != nil {
		return opts, ports, err
	}
	opts.qtKeyboardMode = p.keyboardMode(locale)
	if opts.qtKeyboardMode == "shortcut" {
		opts.qtKeyboardShortcut = p.value("keyboard-shortcut")
		_, err = parseInputShortcut(opts.qtKeyboardShortcut)
	}
	return opts, ports, err
}

func (p *qtProfile) setInputPort(key, value, name string) error {
	if !validQtPort(value) {
		return localize.New("Invalid device for an MSX input port.")
	}
	p.Values[key] = value
	delete(p.Values, key+"-name")
	if qtControllerID.MatchString(value) {
		p.Values[key+"-name"] = strings.TrimSpace(name)
	}
	return nil
}

type qtInput struct {
	ports         qtPorts
	connected     [2]bool
	switches      [2]byte
	mouseSlot     int
	mouseOverride bool
}

func (i *qtInput) mousePort() int {
	if i.mouseOverride {
		return i.mouseSlot
	}
	for port, device := range i.ports {
		if device == "mouse" {
			return port
		}
	}
	return -1
}

func (i *qtInput) source(port int) msx.JoystickSource {
	if port == i.mousePort() {
		return msx.JoystickMouse
	}
	switch i.ports[port] {
	case "keypad":
		return msx.JoystickKeypad
	case "mouse", "off":
		return msx.JoystickNone
	}
	if i.connected[port] {
		return msx.JoystickGamepad
	}
	if i.ports[port] == "auto" && port == 0 && i.ports[1] != "keypad" {
		return msx.JoystickKeypad
	}
	return msx.JoystickNone
}

func (i *qtInput) reset(m *msx.Machine) {
	for port := range i.ports {
		m.SetJoystickSource(port, i.source(port))
		m.SetJoystickState(port, i.switches[port])
	}
	if port := i.mousePort(); port >= 0 {
		m.SetMouseConnected(port, true)
	}
}

// A session may unplug the configured mouse or reserve a free automatic port.
// The profile selection is kept for the next power-on.
func (i *qtInput) setMousePort(m *msx.Machine, port int) bool {
	if port < -1 || port >= len(i.ports) {
		return false
	}
	if port >= 0 && i.ports[port] != "mouse" &&
		(i.ports[port] != "auto" || i.connected[port]) {
		return false
	}
	previous := i.mousePort()
	if previous == port {
		return true
	}
	i.mouseSlot, i.mouseOverride = port, true
	if previous >= 0 {
		m.SetJoystickSource(previous, i.source(previous))
	}
	if port >= 0 {
		m.SetJoystickSource(port, msx.JoystickMouse)
		m.SetMouseConnected(port, true)
	}
	return true
}

func (i *qtInput) assignGamepad(m *msx.Machine, port int, connected bool) {
	device := i.ports[port]
	if port == i.mousePort() || (device != "auto" && !qtControllerID.MatchString(device)) {
		return
	}
	i.connected[port], i.switches[port] = connected, 0
	m.SetJoystickSource(port, i.source(port))
}

func (i *qtInput) gamepadState(m *msx.Machine, port int, switches byte, resync bool) {
	if !i.connected[port] {
		return
	}
	i.switches[port] = switches
	if resync {
		m.SetJoystickState(port, switches)
	} else {
		m.FeedJoystickState(port, switches)
	}
}
