package svup

import (
	"fmt"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// parties lists the V-vote and M-vote broadcasters for a four-party phase.
func parties() []dissy.ID { return []dissy.ID{"P1", "P2", "P3", "P4"} }

// checkParty validates that this actor runs at a participant of the four-party
// protocol.
func checkParty(party dissy.ID) {
	if !slices.Contains(parties(), party) {
		panic(dissy.Violation{Message: "SVUP4 and ABA4 require P1, P2, P3, P4"})
	}
}

// broadcastID names a child by its stage and designated sender so their votes
// remain distinguishable.
func broadcastID(stage, sender dissy.ID) dissy.ID { return stage + sender }

// phaseID names the SVUP child belonging to a particular ABA phase.
func phaseID(phase int) dissy.ID { return dissy.ID(fmt.Sprintf("Phase%d", phase)) }

// prepareBroadcasts configures both broadcast stages for every sender, even
// before this party knows its own M-vote.
// DISSYF SNIPPET SVUPPrepare BEGIN
func (machine *SVUP4) prepareBroadcasts(schedule *dissy.Schedule) {
	checkParty(machine.Me())
	for _, stage := range []dissy.ID{"vote", "major"} {
		for _, sender := range parties() {
			child := broadcastID(stage, sender)
			schedule.Type(child, "Bracha4")
			schedule.Input(child, "sender", sender)
		}
	}
}

// DISSYF SNIPPET SVUPPrepare END

// Count distinct broadcasters. Malformed adversarial bodies mean 0, just
// as if that broadcaster had chosen 0; every honest receiver agrees on it.
// DISSYF SNIPPET SVUPVotes BEGIN
type votes map[util.Bit]int

func (machine *SVUP4) votes() votes {
	countV := votes{}
	for _, sender := range parties() {
		b, ok := machine.Outputs.GetAsZ[util.Bit](broadcastID("vote", sender), "msg")
		if ok {
			countV[b]++
		}
	}
	return countV
}

// DISSYF SNIPPET SVUPVotes END

// supportsMajor checks whether the available V-votes can justify broadcasting
// an M-vote for b.
// DISSYF SNIPPET SVUPMajor BEGIN
func (countV votes) supportsMajor(b util.Bit) bool {
	// At least two V-votes for b and one for 1-b.
	return countV[b] >= 2 && countV[1-b] >= 1
}

// DISSYF SNIPPET SVUPMajor END

// GetAsZ peeks: an early M-vote remains available for later supporting V-votes.
// DISSYF SNIPPET SVUPAdmit BEGIN
func (machine *SVUP4) admittedMajor(countV votes) votes {
	countM := votes{}
	for _, sender := range parties() {
		b, ok := machine.Outputs.GetAsZ[util.Bit](
			broadcastID("major", sender), "msg")
		if ok && countV[b] >= 2 && countV[1-b] >= 1 {
			countM[b]++
		}
	}
	return countM
}

// DISSYF SNIPPET SVUPAdmit END

// readyVotes tallies READY messages for this ABA session independently of the
// phase children.
func (machine *ABA4) readyVotes() votes {
	return countReadyVotes(machine.Messages, parties())
}

// countReadyVotes counts each listed sender once. Every party interprets a
// malformed ready bit using the same zero default.
func countReadyVotes(messages dissy.Messages, members []dissy.ID) votes {
	counts := votes{}
	for _, sender := range members {
		if b, ok := messages.GetAsZ[util.Bit](sender, "ready"); ok {
			counts[b]++
		}
	}
	return counts
}
