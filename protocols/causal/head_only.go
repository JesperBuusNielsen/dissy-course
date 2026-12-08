package causal

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/clocked"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// HeadOnlyDelivery deliberately examines only the head of its pending queue.
// It uses the same interface, stamps, and delivery guard as CausalDelivery,
// but a blocked message prevents a later arrival from making causal progress.
type HeadOnlyDelivery struct {
	dissy.Ports
	started dissy.Once
	// Clock that includes local sends and histories already delivered to the parent.
	ParentVC clocked.Clock
	// Number of upper outputs per sender, used to check the next delivery.
	Delivered clocked.Clock
	// Lower arrivals that this endpoint has yet to deliver to its parent.
	pending []broadcast.Arrival[StampedMessage]
}

// Activate stops at a blocked queue head so the exercise can expose an enabled
// delivery stranded behind it.
func (machine *HeadOnlyDelivery) Activate(schedule *dissy.Schedule) {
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
	// Add new outputs from the broadcast child to pending.
	for arrival := range util.Outputs[broadcast.Arrival[StampedMessage]](machine.Outputs, "broadcast", "arrivals") {
		machine.pending = append(machine.pending, arrival)
	}

	// Deliberate mistake: stop at the first blocked message, retaining it and
	// every later arrival even when one of those arrivals is ready.
	pending := machine.pending
	machine.pending = nil
	for index, arrival := range pending {
		message := arrival.Body
		if !ready(arrival, machine.Delivered) {
			machine.pending = append(machine.pending, pending[index:]...)
			break
		}
		schedule.Output("arrivals", broadcast.Arrival[dissy.Body]{Sender: arrival.Sender, Body: message.Body})
		// Update both clocks to reflect this delivery.
		machine.Delivered.Tick(arrival.Sender)
		machine.ParentVC.Merge(message.VC)
	}
}
