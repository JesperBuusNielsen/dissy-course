// Package fifo implements a deliberately basic FIFO channel without a window.
// Adding a window is a student exercise. Both ends are deliberately oblivious
// to the Go type carried by their application-facing streams.
package fifo

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// FIFOS is the sending end of a FIFO channel. It reads its destination from
// input "peer" and forwards input stream "outgoing". Its zero value is ready
// for the framework to bind.
// Its counter c is the number of messages scheduled for sending at this
// endpoint.
// DISSYF SNIPPET FIFOSstruct BEGIN
type FIFOS struct {
	dissy.Ports
	c uint64
}

// DISSYF SNIPPET FIFOSstruct END

// Activate numbers the parent's outgoing stream from one and schedules a send
// to the configured peer for each item.
// DISSYF SNIPPET FIFOS BEGIN
func (machine *FIFOS) Activate(schedule *dissy.Schedule) {
	peer, ok := machine.Inputs.GetAs[dissy.ID]("peer")
	if !ok {
		return
	}
	for body, ok := machine.Inputs.Next("outgoing");
		ok;
		body, ok = machine.Inputs.Next("outgoing") {
		schedule.Send(peer, util.ToID(machine.c+1), body)
		machine.c++
	}
}

// DISSYF SNIPPET FIFOS END

// FIFOR is the receiving end of a FIFO channel. It reads its source from input
// "peer" and writes output stream "incoming". Its zero value is ready for the
// framework to bind.
// Its counter c is the number of ordered bodies already given to the parent.
// Each next listen depends on that local progress.
// DISSYF SNIPPET FIFORstruct BEGIN
type FIFOR struct {
	dissy.Ports
	started dissy.Once
	c       uint64
}

// DISSYF SNIPPET FIFORstruct END

// Activate listens for the next expected sequence number and returns the
// corresponding body on incoming before advancing.
// DISSYF SNIPPET FIFOR BEGIN
func (machine *FIFOR) Activate(schedule *dissy.Schedule) {
	peer, ok := machine.Inputs.GetAs[dissy.ID]("peer")
	if !ok {
		return
	}
	if machine.started.First() {
		schedule.Listen(peer, util.ToID(machine.c+1))
		return
	} else {
		body, ok := machine.Messages.Get(peer, util.ToID(machine.c+1))
		if !ok {
			return
		}
		schedule.Output("incoming", body)
		machine.c++
		schedule.Listen(peer, util.ToID(machine.c+1))
	}
}

// DISSYF SNIPPET FIFOR END
