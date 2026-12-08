// Package bracha implements reliable broadcast for four or seven parties and
// includes the deliberately faulty variants used in exercises.
package bracha

import (
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// Bracha4 implements reliable broadcast for four parties and t=1.
// Its zero value is ready to use; message bodies are opaque JSON.
// Each party's parent supplies the sender. The designated sender's parent also
// supplies msg. The Once guards belong to this party and this broadcast
// session.
// listened guards opening the receive ports. msgSent, echoSent and readySent
// each guard one outgoing protocol action, even when later arrivals also
// satisfy its condition.
// DISSYF SNIPPET Bracha4struct BEGIN
type Bracha4 struct {
	dissy.Ports
	listened  dissy.Once
	msgSent   dissy.Once
	echoSent  dissy.Once
	readySent dissy.Once
}

// DISSYF SNIPPET Bracha4struct END

// Activate processes the MSG, ECHO and READY messages already delivered to this
// endpoint. Agreement concerns the opaque msg returned to each honest parent.
// DISSYF SNIPPET Bracha4 BEGIN
func (machine *Bracha4) Activate(schedule *dissy.Schedule) {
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

	if message, ok := util.MessageFromAtLeast(machine.Messages, parties, "ready", 2); ok && machine.readySent.First() {
		schedule.SendAll(parties, "ready", message)
	}

	if message, ok := util.MessageFromAtLeast(machine.Messages, parties, "ready", 3); ok {
		schedule.Output("msg", message)
		schedule.Terminate()
	}
}

// DISSYF SNIPPET Bracha4 END
