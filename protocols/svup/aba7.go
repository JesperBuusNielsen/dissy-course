package svup

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// ABA7 composes successive SVUP7 phases for the seven fixed parties. It uses
// the same phase state and vote/decide interface as the four-party shell.
type ABA7 ABA4

// Activate drives the local phase children and publishes the seven-party
// agreement result to the parent.
func (machine *ABA7) Activate(schedule *dissy.Schedule) {
}

// startPhase creates and supplies the next SVUP7 child.
func (machine *ABA7) startPhase(schedule *dissy.Schedule, vote util.Bit) {
}

// doBrachaReadies handles READY messages for the enclosing agreement.
func (machine *ABA7) doBrachaReadies(schedule *dissy.Schedule) {
}
