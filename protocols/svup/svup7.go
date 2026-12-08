package svup

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// SVUP7 is one vote-update phase for P1–P7, tolerating two Byzantine parties.
// Register Bracha7 for both broadcast stages. Input "vote" and outputs "update"
// and "decide" are numeric util.Bit values. UPDATE is one-shot but nonterminal:
// a late V-vote may still enable DECIDE. The zero value is ready to use.
// Its Once guards remember whether this endpoint has started its phase, issued
// an M-vote and given its update to the parent.
type SVUP7 struct {
	dissy.Ports
	started   dissy.Once
	majorSent dissy.Once
	updated   dissy.Once
}

// Activate interprets the local phase input and the available child outputs for
// the seven-party exercise.
func (machine *SVUP7) Activate(schedule *dissy.Schedule) {
}
