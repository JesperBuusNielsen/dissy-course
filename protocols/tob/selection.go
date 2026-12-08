package tob

import (
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// candidateID names this sender's current broadcast, which may have started
// several selections ago.
func (machine *ThreeBracha) candidateID(sender dissy.ID) dissy.ID {
	return candidateID(machine.heads[sender], sender)
}

// agreementID names the ABA child voting on this sender in the current
// selection.
func (machine *ThreeBracha) agreementID(sender dissy.ID) dissy.ID {
	return agreementID(machine.round, sender)
}

// wakeID names the peer message that invites an idle party to join this
// selection.
func (machine *ThreeBracha) wakeID() dissy.ID {
	return wakeID(machine.round)
}

// prepare creates the first broadcast for each sender before starting the first
// selection.
func (machine *ThreeBracha) prepare(schedule *dissy.Schedule) {
	if !slices.Contains(parties(), machine.Me()) {
		panic(dissy.Violation{Message: "ThreeBracha requires P1, P2, P3, P4"})
	}
	machine.heads = make(map[dissy.ID]uint64)
	for _, sender := range parties() {
		machine.heads[sender] = 1
		machine.prepareCandidate(schedule, sender)
	}
	machine.prepareSelection(schedule)
}

// prepareCandidate configures the broadcast child for one candidate generation.
func (machine *ThreeBracha) prepareCandidate(schedule *dissy.Schedule, sender dissy.ID) {
	startCandidate(schedule, sender, machine.candidateID(sender), "Bracha4")
}

// prepareSelection starts a fresh ABA per sender. The candidate broadcasts stay
// in place so a peer can vote using a delivery it has already seen.
func (machine *ThreeBracha) prepareSelection(schedule *dissy.Schedule) {
	machine.round++
	machine.active = false
	machine.voted = make(map[dissy.ID]bool)
	startSelection(schedule, parties(), machine.round, "ABA4")
}

// collectIngress appends unread payments behind the prefix already proposed.
func (machine *ThreeBracha) collectIngress() {
	machine.pending = appendIngress(machine.pending, machine.Inputs)
}

// collectProposals peeks at the current broadcast for each sender. A missing
// entry means its proposal has yet to reach this replica.
func (machine *ThreeBracha) collectProposals() map[dissy.ID]dissy.Body {
	return proposalHeads(machine.Outputs, parties(), machine.heads)
}

// collectDecisions peeks at the decisions available from this round's ABA
// children.
func (machine *ThreeBracha) collectDecisions() map[dissy.ID]util.Bit {
	return selectionBits(machine.Outputs, parties(), machine.round)
}

// countSelected counts children that have decided to include their sender.
func countSelected(decisions map[dissy.ID]util.Bit) int {
	count := 0
	for _, bit := range decisions {
		if bit == 1 {
			count++
		}
	}
	return count
}

// selectedProposals assembles the common batch in sender order once every
// decision and every included body is available locally.
// DISSYF SNIPPET ThreeBrachaCore BEGIN
func selectedProposals(decisions map[dissy.ID]util.Bit, proposals map[dissy.ID]dissy.Body) ([]dissy.Body, bool) {
	if len(decisions) != 4 {
		return nil, false
	}
	var core []dissy.Body
	for _, sender := range parties() {
		if decisions[sender] == 1 {
			body, ok := proposals[sender]
			if !ok {
				return nil, false
			}
			core = append(core, body) // Include every 1, in fixed sender order.
		}
	}
	return core, true
}

// DISSYF SNIPPET ThreeBrachaCore END

// advanceSelected starts successors for selected heads. When this replica's
// head is selected it can release its frozen prefix and propose the payments
// that arrived behind it.
// DISSYF SNIPPET ThreeBrachaAdvance BEGIN
func (machine *ThreeBracha) advanceSelected(schedule *dissy.Schedule, decisions map[dissy.ID]util.Bit) {
	for _, sender := range parties() {
		if decisions[sender] == 0 {
			continue // This exact Bracha instance remains the sender's head.
		}
		if sender == machine.Me() {
			machine.pending = machine.pending[machine.offered:]
			machine.offered, machine.proposed = 0, false
		}
		machine.heads[sender]++
		machine.prepareCandidate(schedule, sender)
	}
	// No Retire here: earlier Bracha and ABA sends may still help slower peers.
	machine.prepareSelection(schedule)
}

// DISSYF SNIPPET ThreeBrachaAdvance END
