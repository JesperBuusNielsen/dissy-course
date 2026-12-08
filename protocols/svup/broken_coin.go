package svup

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// BrokenCoinSVUP4 is the teaching variant whose local coin always returns 0.
// It otherwise follows SVUP4, including admission and late decisions. The
// explicit Activate keeps the one changed rule visible without altering the
// book-facing SVUP4 implementation. The fixed result remains a recorded Choice.
type BrokenCoinSVUP4 struct{ SVUP4 }

// Activate uses the ordinary phase interface so the example can assign the
// fixed coin to individual parties.
func (machine *BrokenCoinSVUP4) Activate(schedule *dissy.Schedule) {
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
		schedule.Output("update", schedule.Choice("coin", func() util.Bit { return 0 }))
	}
}
