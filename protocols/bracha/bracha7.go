package bracha

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// Bracha7 implements reliable broadcast for P1–P7 with at most two Byzantine
// parties. Each caller supplies "sender". The sender's caller then supplies "msg".
// It outputs one opaque body on "msg". Its zero value is ready to use.
type Bracha7 struct {
	dissy.Ports
	// Each endpoint opens its peer listens once in this broadcast session.
	listened dissy.Once
	// The designated sender publishes its parent’s message once.
	msgSent dissy.Once
	// This endpoint may ECHO only once, across all its activations.
	echoSent dissy.Once
	// This endpoint may send READY only once.
	readySent dissy.Once
}

// Activate handles one party's endpoint in the seven-party reliable broadcast.
func (machine *Bracha7) Activate(schedule *dissy.Schedule) {
}
