package tob

import (
	"slices"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// FiveBracha selects at least five of seven proposal heads. It has exactly the
// same durable protocol state and ingress/egress streams as ThreeBracha.
type FiveBracha ThreeBracha

// parties7 lists the replicas in the order used to assemble a seven-party
// selection.
func parties7() []dissy.ID { return []dissy.ID{"P1", "P2", "P3", "P4", "P5", "P6", "P7"} }

// Activate drives the seven-party ordering service and passes ordered
// transactions individually to its parent.
func (machine *FiveBracha) Activate(schedule *dissy.Schedule) {
	if machine.heads == nil {
		machine.prepare(schedule)
	}
	machine.pending = appendIngress(machine.pending, machine.Inputs)
	for {
		proposals := proposalHeads(machine.Outputs, parties7(), machine.heads)
		if !machine.active {
			if !hasWork(machine.Messages, wakeID(machine.round), machine.pending, proposals, machine.lastTime, parties7()) {
				return
			}
			machine.active = true
			schedule.SendAll(parties7(), wakeID(machine.round), true)
		}
		if !machine.proposed {
			own := candidateID(machine.heads[machine.Me()], machine.Me())
			batch := newProposal(schedule, own, append([]Transaction{}, machine.pending...), machine.lastTime)
			schedule.Input(own, "msg", batch)
			machine.proposed, machine.offered = true, len(machine.pending)
		}

		decisions := machine.selectHeads(schedule, proposals)
		core, ready := selectedSeven(decisions, proposals)
		if !ready {
			return
		}
		transactions, stamp := proposalContents(core, machine.lastTime, thirdHighest)
		machine.lastTime = later(machine.lastTime, stamp)
		for _, transaction := range stampTransactions(transactions, machine.lastTime) {
			schedule.Output("egress", transaction)
		}
		machine.advance(schedule, decisions)
		machine.nextRound(schedule)
	}
}

// prepare creates the first broadcast for each sender before the first
// selection starts.
func (machine *FiveBracha) prepare(schedule *dissy.Schedule) {
	if !slices.Contains(parties7(), machine.Me()) {
		panic(dissy.Violation{Message: "FiveBracha requires P1 through P7"})
	}
	machine.heads = make(map[dissy.ID]uint64)
	for _, sender := range parties7() {
		machine.heads[sender] = 1
		startCandidate(schedule, sender, candidateID(1, sender), "Bracha7")
	}
	machine.nextRound(schedule)
}

// nextRound starts the next seven inclusion decisions for the current candidate
// heads.
func (machine *FiveBracha) nextRound(schedule *dissy.Schedule) {
	machine.round++
	machine.active = false
	machine.voted = make(map[dissy.ID]bool)
	startSelection(schedule, parties7(), machine.round, "ABA7")
}

// selectHeads feeds the seven agreement instances and returns the decisions
// available at this replica.
func (machine *FiveBracha) selectHeads(schedule *dissy.Schedule, proposals map[dissy.ID]dissy.Body) (decisions map[dissy.ID]util.Bit) {
	return
}

// selectedSeven reports when the included proposals are available together in
// their agreed order.
func selectedSeven(decisions map[dissy.ID]util.Bit, proposals map[dissy.ID]dissy.Body) (core []dissy.Body, ready bool) {
	return
}

// advance moves the selected senders to their next proposals.
func (machine *FiveBracha) advance(schedule *dissy.Schedule, decisions map[dissy.ID]util.Bit) {
}

// thirdHighest chooses a ledger time from the stamps selected by the
// seven-party protocol.
func thirdHighest(stamps []time.Time) (stamp time.Time) {
	return
}
