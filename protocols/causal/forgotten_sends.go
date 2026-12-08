package causal

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/clocked"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// ForgottenSendsDelivery deliberately rebuilds its sending clock from upper
// outputs. A local publication whose self-copy has not yet been output is
// forgotten, so the next send can reuse its sequence number.
type ForgottenSendsDelivery struct {
	dissy.Ports
	started dissy.Once
	// Clock rebuilt from delivered counts when this variant stamps a send.
	ParentVC clocked.Clock
	// Number of upper outputs per sender, used to check the next delivery.
	Delivered clocked.Clock
	// Lower arrivals that this endpoint has yet to deliver to its parent.
	pending []broadcast.Arrival[StampedMessage]
}

// Activate stamps each publication from the upper delivery counts, which can
// miss an earlier local send.
func (machine *ForgottenSendsDelivery) Activate(schedule *dissy.Schedule) {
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

	// Rebuilding from outputs loses local sends that have not been output yet.
	for body := range util.Inputs[dissy.Body](machine.Inputs, "sendall") {
		machine.ParentVC = machine.Delivered.Clone()
		machine.ParentVC.Tick(machine.Me())
		message := StampedMessage{VC: machine.ParentVC.Clone(), Body: body}
		schedule.Input("broadcast", "sendall", message)
	}
	// Add new outputs from the broadcast child to pending.
	for arrival := range util.Outputs[broadcast.Arrival[StampedMessage]](machine.Outputs, "broadcast", "arrivals") {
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
