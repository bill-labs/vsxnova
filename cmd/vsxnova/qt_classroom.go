//go:build msxqt

package main

// #include <stdint.h>
import "C"

import (
	"net/url"
	"strings"

	"go.one-one.info/vsxnova/internal/classnet"
)

func (s *machineSession) qtClassroomLink() map[string]any {
	if s.opts.classnet == "" || s.opts.serialLink.Backend != "" {
		return nil
	}
	link := classnet.Link{Station: int(s.opts.station)}
	if s.classroom != nil {
		link = s.classroom.Link()
	}
	if s.opts.teacher && link.Remote == "" {
		state := "offline"
		if link.Listen != "" {
			state = "listening"
		}
		return map[string]any{"role": "teacher", "state": state, "address": link.Listen, "pupils": link.Pupils}
	}

	state, _, _ := strings.Cut(link.State, ":")
	if state == "" {
		state = "offline"
	}
	address := ""
	if endpoint, err := url.Parse(link.Remote); err == nil {
		address = endpoint.Host
	}
	if s.opts.teacher {
		return map[string]any{"role": "teacher", "state": state, "address": address, "pupils": link.Pupils}
	}
	return map[string]any{"role": "student", "state": state, "address": address, "station": link.Station, "teacherPresent": link.TeacherPresent}
}

//export msxClassroomLink
func msxClassroomLink(handle C.uintptr_t) *C.char {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil {
		return jsonResponse(nil, nil)
	}
	return jsonResponse(g.session.qtClassroomLink(), nil)
}
