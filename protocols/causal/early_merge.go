package causal

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/clocked"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// EarlyMergeDelivery deliberately imports raw arrivals into its sending clock
// before exposing them to its parent. Later publications can therefore wait
// for messages outside their upper causal past. Honest reliable broadcast still
// releases those waits once the extra predecessors arrive and are output.
type EarlyMergeDelivery struct {
	dissy.Ports
	started dissy.Once
	// Clock used to stamp sends, including raw arrivals in this faulty variant.
	ParentVC clocked.Clock
	// Number of upper outputs per sender, used to check the next delivery.
	Delivered clocked.Clock
	// Lower arrivals that this endpoint has yet to deliver to its parent.
	pending []broadcast.Arrival[StampedMessage]
}

// Activate updates its sending clock on raw child arrivals so the exercise can
// expose an invented dependency.
func (machine *EarlyMergeDelivery) Activate(schedule *dissy.Schedule) {
	config, ok := machine.Inputs.GetAs[broadcast.Config]("config")
	if !ok {
		return
	}
	// Check membership and configure the broadcast child once.
	if machine.started.First() {
		config.Check(machine.Me())
		schedule.Type("broadcast", "Broadcast")
		schedule.Input("broadcast", "config", config)
	}

	// Broadcast new messages with the parent's updated vector clock.
	for body := range util.Inputs[dissy.Body](machine.Inputs, "sendall") {
		machine.ParentVC.Tick(machine.Me())
		message := StampedMessage{VC: machine.ParentVC.Clone(), Body: body}
		schedule.Input("broadcast", "sendall", message)
	}
	// This early merge imports even arrivals that remain hidden from the parent.
	for arrival := range util.Outputs[broadcast.Arrival[StampedMessage]](machine.Outputs, "broadcast", "arrivals") {
		machine.ParentVC.Merge(arrival.Body.VC)
		machine.pending = append(machine.pending, arrival)
	}

	// Output ready pending messages and retain the rest.
	pending := machine.pending
	machine.pending = nil
	for _, arrival := range pending {
		message := arrival.Body
		if !ready(arrival, machine.Delivered) {
			machine.pending = append(machine.pending, arrival)
			continue
		}
		schedule.Output("arrivals", broadcast.Arrival[dissy.Body]{Sender: arrival.Sender, Body: message.Body})
		// Update both clocks to reflect this delivery.
		machine.Delivered.Tick(arrival.Sender)
		machine.ParentVC.Merge(message.VC)
	}
}
