package svup

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// doBrachaReadies runs Bracha's READY exchange. Two matching READYs establish
// a result; three set brachaDone. Activate owns retirement and termination.
// DISSYF SNIPPET ABAReadies BEGIN
func (machine *ABA4) doBrachaReadies(schedule *dissy.Schedule) {
	if machine.listened.First() {
		checkParty(machine.Me())
		for _, party := range parties() {
			schedule.Listen(party, "ready")
		}
	}

	// Like Bracha's ECHO threshold, a DECIDE from any phase starts READY.
	if machine.hasResult && machine.readySent.First() {
		schedule.SendAll(parties(), "ready", machine.result)
	}

	ready := machine.readyVotes()
	if b, ok := ready.fromAtLeast(2); ok && machine.readySent.First() {
		machine.result, machine.hasResult = b, true
		schedule.SendAll(parties(), "ready", b)
	}

	if b, ok := ready.fromAtLeast(3); ok {
		machine.result, machine.brachaDone = b, true
	}
}

// DISSYF SNIPPET ABAReadies END

// fromAtLeast reports a bit seen from at least threshold distinct voters.
func (counts votes) fromAtLeast(threshold int) (util.Bit, bool) {
	for _, b := range []util.Bit{0, 1} {
		if counts[b] >= threshold {
			return b, true
		}
	}
	return 0, false
}
