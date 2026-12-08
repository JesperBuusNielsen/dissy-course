package tob

import (
	"fmt"
	"slices"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// FourBracha orders proposals from P1, P2, P3, P4 using one Bracha4 per sender
// per phase. Register it as "TOB" and register Bracha4 under its ordinary name.
// Give it Input("start", true) at every replica to prepare its receivers even
// when that replica has no payment to propose yet.
// It preserves agreement but can stall forever if any sender withholds a
// proposal. Its zero value is ready to use; streams are ingress and egress.
// phase names the current set of broadcasts. proposed records that the local
// party supplied its batch for this phase, including when that batch was empty.
// lastTime records the preceding merged phase’s ledger time, including phases
// with no output records.
// DISSYF SNIPPET FourBrachaStruct BEGIN
type FourBracha struct {
	dissy.Ports
	phase    uint64
	proposed bool
	lastTime time.Time
}

// DISSYF SNIPPET FourBrachaStruct END

// Activate proposes once there is local work or another proposal has arrived,
// then emits the four senders' batches in fixed order.
// DISSYF SNIPPET FourBracha BEGIN
func (machine *FourBracha) Activate(schedule *dissy.Schedule) {
	if machine.phase == 0 {
		machine.phase = 1
		machine.preparePhase(schedule)
	}
	for {
		proposals := machine.collectProposals()
		if !machine.proposed {
			proposal := machine.takeIngress()
			// Another sender's completed broadcast wakes even an empty proposer.
			if len(proposal) > 0 || len(proposals) > 0 {
				batch := machine.makeProposal(schedule, proposal)
				schedule.Input(machine.broadcastID(machine.Me()), "msg", batch)
				machine.proposed = true
			}
		}
		if len(proposals) != 4 {
			return
		}

		// Preserve each sender's list, in the same fixed sender order everywhere.
		for _, transaction := range machine.mergeProposals(proposals) {
			schedule.Output("egress", transaction)
		}
		machine.phase++
		machine.proposed = false
		machine.preparePhase(schedule)
	}
}

// DISSYF SNIPPET FourBracha END

// parties lists the four replicas in the order used to assemble a common batch.
func parties() []dissy.ID { return []dissy.ID{"P1", "P2", "P3", "P4"} }

// broadcastID names one sender's broadcast within this phase.
func (machine *FourBracha) broadcastID(sender dissy.ID) dissy.ID {
	return dissy.ID(fmt.Sprintf("Phase%d%s", machine.phase, sender))
}

// preparePhase opens every replica's four broadcast endpoints, including those
// at replicas with no payment to propose.
// DISSYF SNIPPET FourBrachaPrepare BEGIN
func (machine *FourBracha) preparePhase(schedule *dissy.Schedule) {
	machine.checkParty()
	for _, sender := range parties() {
		child := machine.broadcastID(sender)
		schedule.Type(child, "Bracha4")
		schedule.Input(child, "sender", sender)
	}
}

// DISSYF SNIPPET FourBrachaPrepare END

// checkParty enforces the membership assumed by this protocol's four-broadcast
// barrier.
func (machine *FourBracha) checkParty() {
	if !slices.Contains(parties(), machine.Me()) {
		panic(dissy.Violation{Message: "FourBracha requires P1, P2, P3, P4"})
	}
}

// takeIngress consumes available payment envelopes in stream order to build
// this replica's proposal.
func (machine *FourBracha) takeIngress() []Transaction {
	proposal := []Transaction{} // An empty proposal is a JSON list, too.
	for body := range util.Inputs[dissy.Body](machine.Inputs, "ingress") {
		if transaction, ok := DecodePayment(body); ok {
			proposal = append(proposal, transaction)
		}
	}
	return proposal
}

// collectProposals peeks at completed broadcasts in sender order. Repeated
// activations can revisit earlier deliveries while waiting for the fourth.
// DISSYF SNIPPET FourBrachaCollect BEGIN
func (machine *FourBracha) collectProposals() []dissy.Body {
	var proposals []dissy.Body
	for _, sender := range parties() {
		proposal, ok := machine.Outputs.Get(machine.broadcastID(sender), "msg")
		if ok {
			// Malformed proposals still count as received; decode when merging.
			proposals = append(proposals, proposal)
		}
	}
	return proposals
}

// DISSYF SNIPPET FourBrachaCollect END
