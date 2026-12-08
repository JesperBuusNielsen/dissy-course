// Package broadcast provides a body stream broadcast to a fixed participant set.
package broadcast

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/buffered"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// Arrival is the shared broadcast and Causal output envelope. The sender comes
// from the channel endpoint; Body is interpreted by the layer reading it.
type Arrival[T any] struct {
	// Origin supplied by the broadcast service from the sending endpoint.
	Sender dissy.ID `json:"sender"`
	// Payload in the form expected at this output port. The Causal child and its
	// parent read different payload types.
	Body T `json:"body"`
}


// PlainBroadcast uses one BufferedChannel per peer, including self. Register it
// under "Broadcast" to supply Causal's broadcast service. It assumes honest
// participants and provides no Byzantine agreement or ordering guarantee.
// Input "config" supplies Config; "sendall" carries bodies and "arrivals"
// yields Arrival[Body]. Each sender's input stream retains publications that
// precede its configuration. Recipients can receive after they configure.
// Repeated equal bodies remain distinct occurrences.
type PlainBroadcast struct {
	dissy.Ports
	started dissy.Once
}


// Activate forwards each publication to the per-peer channel children and tags
// each arriving body with the peer that sent it.
func (machine *PlainBroadcast) Activate(schedule *dissy.Schedule) {
	config, ok := machine.Inputs.GetAs[Config]("config")
	if !ok {
		return
	}
	if machine.started.First() {
		config.Check(machine.Me())
		for _, peer := range config.Parties {
			child := ChannelID(machine.Me(), peer)
			schedule.Type(child, "BufferedChannel")
			schedule.Input(child, "config", buffered.Config{Peer: peer, Window: config.Window})
		}
	}
	for body := range util.Inputs[dissy.Body](machine.Inputs, "sendall") {
		for _, peer := range config.Parties {
			schedule.Input(ChannelID(machine.Me(), peer), "outgoing", body)
		}
	}
	for _, peer := range config.Parties {
		child := ChannelID(machine.Me(), peer)
		for body := range util.Outputs[dissy.Body](machine.Outputs, child, "arrivals") {
			schedule.Output("arrivals", Arrival[dissy.Body]{Sender: peer, Body: body})
		}
	}
}
