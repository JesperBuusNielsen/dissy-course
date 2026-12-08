package bracha

import (
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// BadBracha4 omits the two-READY relay rule, deliberately breaking reliable broadcast.
// Its zero value is ready to use; message bodies are opaque JSON.
type BadBracha4 struct {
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


// DISSYF NAMEDPATH BadBracha4
// Activate drives the variant in which a party with two READY messages cannot
// help another party reach the delivery threshold.
func (machine *BadBracha4) Activate(schedule *dissy.Schedule) {
	parties := []dissy.ID{"P1", "P2", "P3", "P4"}
	sender, ok := machine.Inputs.GetAs[dissy.ID]("sender")
	if !ok || !slices.Contains(parties, sender) {
		return
	}

	if machine.listened.First() {
		schedule.Listen(sender, "msg")
		for _, party := range parties {
			schedule.Listen(party, "echo")
			schedule.Listen(party, "ready")
		}
	}

	if message, ok := machine.Inputs.Get("msg"); ok && machine.Me() == sender && machine.msgSent.First() {
		schedule.SendAll(parties, "msg", message)
	}

	if message, ok := machine.Messages.Get(sender, "msg"); ok && machine.echoSent.First() {
		schedule.SendAll(parties, "echo", message)
	}

	if message, ok := util.MessageFromAtLeast(machine.Messages, parties, "echo", 3); ok && machine.readySent.First() {
		schedule.SendAll(parties, "ready", message)
	}

	if message, ok := util.MessageFromAtLeast(machine.Messages, parties, "ready", 3); ok {
		schedule.Output("msg", message)
		schedule.Terminate()
	}
}
