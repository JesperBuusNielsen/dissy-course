package tob

import (
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// ThreeBracha selects a common set of at least three of four proposal heads.
// Register it as TOB, alongside Bracha4, ABA4, and SVUP4. Its interface is the
// same as FourBracha: start prepares receivers, ingress and egress carry payments.
// An unselected sender keeps the same broadcast until a later selection takes it.
// Each sender has a candidate generation in heads. The shared round number
// names the agreement instances that decide which heads to take. pending holds
// local ingress, and offered is the length of the prefix frozen into this
// party's current candidate. voted records whether each ABA child has received
// an input.
// active marks whether this selection has woken. proposed stays true across
// selections until this replica's frozen candidate is actually taken.
// lastTime is the last selection’s agreed ledger time. It bounds the stamp of
// the next batch, even when that batch includes an older held proposal.
// DISSYF SNIPPET ThreeBrachaStruct BEGIN
type ThreeBracha struct {
	dissy.Ports
	round    uint64
	heads    map[dissy.ID]uint64
	voted    map[dissy.ID]bool
	active   bool
	proposed bool
	pending  []Transaction
	offered  int
	lastTime time.Time
}

// DISSYF SNIPPET ThreeBrachaStruct END

// Activate reads payments from the bank, advances the current selection as far
// as the child outputs permit, and returns each ordered payment separately to
// the bank.
// DISSYF SNIPPET ThreeBracha BEGIN
func (machine *ThreeBracha) Activate(schedule *dissy.Schedule) {
	if machine.round == 0 {
		machine.prepare(schedule)
	}
	machine.collectIngress()
	for {
		proposals := machine.collectProposals()
		if !machine.wakeSelection(schedule, proposals) {
			return
		}
		if !machine.proposed {
			batch := machine.makeProposal(schedule)
			schedule.Input(machine.candidateID(machine.Me()), "msg", batch)
			machine.proposed = true
			machine.offered = len(machine.pending)
		}

		// Give every available proposal a 1 before considering any 0 inputs.
		for _, sender := range parties() {
			if _, arrived := proposals[sender]; arrived && !machine.voted[sender] {
				schedule.Input(machine.agreementID(sender), "vote", 1)
				machine.voted[sender] = true
			}
		}
		decisions := machine.collectDecisions()
		if countSelected(decisions) >= 3 {
			for _, sender := range parties() {
				if !machine.voted[sender] {
					schedule.Input(machine.agreementID(sender), "vote", 0)
					machine.voted[sender] = true
				}
			}
		}
		core, ready := selectedProposals(decisions, proposals)
		if !ready { // All four decisions, and the body of every selected proposal.
			return
		}
		for _, transaction := range machine.mergeProposals(core) {
			schedule.Output("egress", transaction)
		}
		machine.advanceSelected(schedule, decisions)
	}
}

// DISSYF SNIPPET ThreeBracha END
