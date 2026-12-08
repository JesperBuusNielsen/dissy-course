package tob

import (
	"fmt"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// candidateID names a sender's Bracha session by candidate generation. Skipping
// that sender in a selection leaves its session name unchanged.
func candidateID(generation uint64, sender dissy.ID) dissy.ID {
	return dissy.ID(fmt.Sprintf("Candidate%d%s", generation, sender))
}

// agreementID names one inclusion decision by selection round and candidate
// sender.
func agreementID(round uint64, sender dissy.ID) dissy.ID {
	return dissy.ID(fmt.Sprintf("Select%d%s", round, sender))
}

// wakeID separates wake messages for successive selections on the TOB actor's
// own message port.
func wakeID(round uint64) dissy.ID { return dissy.ID(fmt.Sprintf("wake%d", round)) }

// startCandidate binds a broadcast child and supplies the same designated
// sender at every replica.
func startCandidate(schedule *dissy.Schedule, sender, child, broadcast dissy.ID) {
	schedule.Type(child, broadcast)
	schedule.Input(child, "sender", sender)
}

// startSelection listens for peer wakes and binds an independent agreement
// child for each sender.
func startSelection(schedule *dissy.Schedule, members []dissy.ID, round uint64, agreement dissy.ID) {
	for _, sender := range members {
		schedule.Listen(sender, wakeID(round))
		schedule.Type(agreementID(round, sender), agreement)
	}
}

// appendIngress drains the local payment stream, retaining valid envelope
// shapes in arrival order. The bank verifies payment authority.
func appendIngress(pending []Transaction, inputs dissy.Inputs) []Transaction {
	for body := range util.Inputs[dissy.Body](inputs, "ingress") {
		if transaction, ok := DecodePayment(body); ok {
			pending = append(pending, transaction)
		}
	}
	return pending
}

// proposalHeads returns the available broadcast bodies indexed by sender. An
// available malformed body can still be selected and interpreted consistently.
func proposalHeads(outputs dissy.Outputs, members []dissy.ID, heads map[dissy.ID]uint64) map[dissy.ID]dissy.Body {
	proposals := make(map[dissy.ID]dissy.Body)
	for _, sender := range members {
		if body, ok := outputs.Get(candidateID(heads[sender], sender), "msg"); ok {
			proposals[sender] = body // Even a malformed broadcast is available.
		}
	}
	return proposals
}

// selectionBits returns only the agreement children that have produced a
// decision for this round.
func selectionBits(outputs dissy.Outputs, members []dissy.ID, round uint64) map[dissy.ID]util.Bit {
	decisions := make(map[dissy.ID]util.Bit)
	for _, sender := range members {
		if bit, ok := outputs.GetAs[util.Bit](agreementID(round, sender), "decide"); ok {
			decisions[sender] = bit
		}
	}
	return decisions
}

// A held empty head alone cannot keep waking new selections. Fresh local
// ingress behind it, a peer's wake, or a nonempty remote head can.
func hasWork(messages dissy.Messages, wake dissy.ID, pending []Transaction, proposals map[dissy.ID]dissy.Body, lastTime time.Time, members []dissy.ID) bool {
	if len(pending) != 0 {
		return true
	}
	for _, sender := range members {
		if _, ok := messages.Get(sender, wake); ok {
			return true
		}
		if body, ok := proposals[sender]; ok && len(decodeProposal(body, lastTime).Transactions) != 0 {
			return true
		}
	}
	return false
}
