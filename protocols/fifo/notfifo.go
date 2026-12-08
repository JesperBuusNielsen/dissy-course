package fifo

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// NotFIFOR deliberately forwards messages without enforcing sequence order.
// It keeps ten numbered listens outstanding, replacing each consumed listen
// with the next unused number. Its zero value is ready for use.
type NotFIFOR struct {
	dissy.Ports
	started dissy.Once
	// First sequence number for which this receiver has yet to open a listen.
	next uint64
}


// Activate forwards the unread arrivals seen in this activation. A numbered
// listen identifies the message but does not impose a delivery order.
func (machine *NotFIFOR) Activate(schedule *dissy.Schedule) {
	peer, ok := machine.Inputs.GetAs[dissy.ID]("peer")
	if !ok {
		return
	}
	if machine.started.First() {
		for l := 1; l <= 10; l++ {
			schedule.Listen(peer, util.ToID(l))
		}
		machine.next = 11
		return
	}
	for from, mid := range machine.Messages.Unread() {
		body, _ := machine.Messages.Get(from, mid)
		schedule.Output("incoming", body)
		schedule.Listen(peer, util.ToID(machine.next))
		machine.next++
	}
}
