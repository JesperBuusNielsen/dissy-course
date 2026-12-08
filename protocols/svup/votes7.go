package svup

import (

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// parties7 gives the fixed membership used by the seven-party exercise.
func parties7() []dissy.ID { return []dissy.ID{"P1", "P2", "P3", "P4", "P5", "P6", "P7"} }

// Prepare one V-vote and one M-vote broadcast per sender.
func (machine *SVUP7) prepareBroadcasts(schedule *dissy.Schedule) {
}

// votes7 records the number of broadcasters supporting each bit in one tally.
type votes7 map[util.Bit]int

// Count distinct V-vote broadcasters. Interpret malformed bodies as zero.
func (machine *SVUP7) votes() (countV votes7) {
	return
}

// Is there a mixed set of five V-votes whose majority is b?
func (countV votes7) supportsMajor(b util.Bit) (supported bool) {
	return
}

// Count only M-votes supported by the available V-votes. Peek rather than
// consume: an early M-vote must remain available for later admission.
func (machine *SVUP7) admittedMajor(countV votes7) (countM votes7) {
	return
}
