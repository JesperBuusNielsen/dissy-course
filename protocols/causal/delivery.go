// Package causal implements causal broadcast for honest parties over unordered
// broadcast streams. Public bodies need not be unique and contain no API MID.
package causal

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/clocked"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// StampedMessage carries the sender's causal history as an opaque broadcast
// body. Its logical identity is the channel-bound sender and that sender's VC
// component; private transport MIDs are separate.
// VC is a copy of the sender’s clock when its caller published Body. Each
// receiver uses VC to decide when Body can be returned on its own arrivals
// stream.
// DISSYF SNIPPET CausalStampedMessage BEGIN
type StampedMessage struct {
	VC   clocked.Clock `json:"vc"`
	Body dissy.Body    `json:"body"`
}

// DISSYF SNIPPET CausalStampedMessage END

// CausalDelivery broadcasts to a fixed group, including self, through the
// Library's Broadcast service. ParentVC includes local sends and delivered
// histories; Delivered counts only upper outputs. Raw arrivals change neither.
// pending holds arrivals from the broadcast child until their causal
// predecessors have been output locally.
// DISSYF SNIPPET CausalDeliveryStruct BEGIN
type CausalDelivery struct {
	dissy.Ports
	started   dissy.Once
	ParentVC  clocked.Clock
	Delivered clocked.Clock
	pending   []broadcast.Arrival[StampedMessage]
}

// DISSYF SNIPPET CausalDeliveryStruct END

// Activate accepts publications from the parent, feeds stamped bodies to the
// broadcast child and releases arrivals whose predecessors are already visible
// to the parent.
// DISSYF SNIPPET CausalDelivery BEGIN
func (machine *CausalDelivery) Activate(schedule *dissy.Schedule) {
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

// DISSYF SNIPPET CausalDelivery END

// ready permits only the next publication from its sender, with every other
// predecessor already output. It is a delivery rule, not a clock operation.
// DISSYF SNIPPET CausalReady BEGIN
func ready(arrival broadcast.Arrival[StampedMessage], delivered clocked.Clock) bool {
	message := arrival.Body
	if message.VC[arrival.Sender] != delivered[arrival.Sender]+1 {
		return false
	}
	for party, count := range message.VC {
		if party != arrival.Sender && count > delivered[party] {
			return false
		}
	}
	return true
}

// DISSYF SNIPPET CausalReady END
