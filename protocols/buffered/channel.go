// Package buffered implements an unordered stream over DISSY's message ports.
package buffered

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// BufferedChannel connects two endpoints in the same session. Input "config"
// supplies the peer and receive-window size; "outgoing" and "arrivals" carry
// streams of opaque bodies. Each end may send. Bodies may arrive out of order.
// The window bounds outstanding listens, not the sender's queued input stream.
type BufferedChannel struct {
	dissy.Ports
	started dissy.Once
	// Last sequence number sent to the configured peer.
	sent uint64
	// Highest sequence number for which this endpoint has opened a receive listen.
	opened uint64
}


// Activate assigns a distinct message ID to each send and maintains this
// endpoint's receive window as arrivals are forwarded to the parent.
func (machine *BufferedChannel) Activate(schedule *dissy.Schedule) {
	config, ok := machine.Inputs.GetAs[Config]("config")
	if !ok {
		return
	}
	if machine.started.First() {
		config.Check()
		for range config.WindowSize() {
			machine.opened++
			schedule.Listen(config.Peer, util.ToID(machine.opened))
		}
	}

	// A self-send must already have its listen; remote sends may precede it.
	for config.Peer != machine.Me() || machine.sent < machine.opened {
		body, ok := machine.Inputs.Next("outgoing")
		if !ok {
			break
		}
		machine.sent++
		schedule.Send(config.Peer, util.ToID(machine.sent), body)
	}
	for from, mid := range machine.Messages.Unread() {
		body, _ := machine.Messages.Get(from, mid)
		schedule.Output("arrivals", body)
		machine.opened++
		schedule.Listen(config.Peer, util.ToID(machine.opened))
	}
}
