package svup

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// ABA4 repeats SVUP4, starting a new phase only on UPDATE. A late DECIDE from
// any phase starts the direct READY termination gadget. Register SVUP4 and
// Bracha4 in the Library. Input and output MIDs are "vote" and "decide".
// phase is the newest child. hasResult distinguishes a known zero bit from an
// unknown result. brachaDone records agreement among enough READY senders to
// retire the local phase children.
// listened, readySent and finished guard three different local actions: opening
// the READY listens, sending READY and completing this shell.
// DISSYF SNIPPET ABAStruct BEGIN
type ABA4 struct {
	dissy.Ports
	phase      int
	result     util.Bit
	hasResult  bool
	brachaDone bool
	listened   dissy.Once
	readySent  dissy.Once
	finished   dissy.Once
}

// DISSYF SNIPPET ABAStruct END

// Activate considers decisions from every started phase. An update from the
// current phase supplies the next vote while the READY exchange can finish the
// whole agreement.
// DISSYF SNIPPET ABA BEGIN
func (machine *ABA4) Activate(schedule *dissy.Schedule) {
	vote, ok := machine.Inputs.GetAs[util.Bit]("vote")
	if !ok {
		return
	}
	if machine.phase == 0 {
		machine.startPhase(schedule, vote)
	}
	// Older phases remain alive after UPDATE and may still DECIDE.
	for phase := 1; phase <= machine.phase; phase++ {
		if b, ok := machine.Outputs.GetAs[util.Bit](phaseID(phase), "decide"); ok {
			machine.result, machine.hasResult = b, true
			break
		}
	}
	machine.doBrachaReadies(schedule)
	if machine.brachaDone && machine.finished.First() {
		for phase := 1; phase <= machine.phase; phase++ {
			schedule.Retire(phaseID(phase))
		}
		schedule.Output("decide", machine.result)
		schedule.Terminate() // The outer READY sends remain obligations.
	}
	if machine.hasResult {
		return
	}
	if b, ok := machine.Outputs.GetAs[util.Bit](phaseID(machine.phase), "update"); ok {
		machine.startPhase(schedule, b)
	}
}

// DISSYF SNIPPET ABA END

// startPhase creates a fresh SVUP child and gives it the vote for this phase.
// DISSYF SNIPPET ABAStart BEGIN
func (machine *ABA4) startPhase(schedule *dissy.Schedule, vote util.Bit) {
	machine.phase++
	child := phaseID(machine.phase)
	schedule.Type(child, "SVUP4")
	schedule.Input(child, "vote", vote)
}

// DISSYF SNIPPET ABAStart END
