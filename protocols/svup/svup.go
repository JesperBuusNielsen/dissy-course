// Package svup contains four- and seven-party stabilizing vote-update primitives
// and the asynchronous Byzantine agreement protocols that compose their phases.
package svup

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// SVUP4 takes a numeric bit "vote". It may output "update" once and can "decide"
// before or after that update.
// UPDATE leaves the actor alive: a delayed V-vote may enable DECIDE.
// Register Bracha4 in the Library. The zero value is ready to use.
// started guards local setup, majorSent permits one M-vote, and updated permits
// one update to the parent. They are separate Once guards because the three
// actions can become enabled in different activations.
// DISSYF SNIPPET SVUPStruct BEGIN
type SVUP4 struct {
	dissy.Ports
	started   dissy.Once
	majorSent dissy.Once
	updated   dissy.Once
}

// DISSYF SNIPPET SVUPStruct END

// Activate runs one phase at one party. Its child broadcasts make the V-votes
// and M-votes available, possibly in different orders at different parties.
// DISSYF SNIPPET SVUP BEGIN
func (machine *SVUP4) Activate(schedule *dissy.Schedule) {
	vote, ok := machine.Inputs.GetAs[util.Bit]("vote")
	if !ok {
		return
	}
	if machine.started.First() {
		machine.prepareBroadcasts(schedule)
		schedule.Input(broadcastID("vote", machine.Me()), "msg", vote)
	}

	countV := machine.votes()
	for _, b := range []util.Bit{0, 1} {
		if countV[b] >= 3 {
			schedule.Output("decide", b)
			schedule.Terminate()
			return
		}
	}
	for _, b := range []util.Bit{0, 1} {
		if countV.supportsMajor(b) && machine.majorSent.First() {
			schedule.Input(broadcastID("major", machine.Me()), "msg", b)
		}
	}

	// Count M-votes whose supporting V-votes are available.
	countM := machine.admittedMajor(countV)
	for _, b := range []util.Bit{0, 1} {
		if countM[b] >= 3 && machine.updated.First() {
			schedule.Output("update", b)
			return
		}
	}
	if countM[0]+countM[1] >= 3 && machine.updated.First() {
		schedule.Output("update", util.RandomBit(schedule, "coin"))
	}
}

// DISSYF SNIPPET SVUP END
