package tob

import dissy "github.com/JesperBuusNielsen/dissy-course"

// wakeSelection sends one wake to all peers when this replica first discovers
// work in the round. Even an idle peer can therefore propose an empty batch. A
// new payment queued behind a held empty candidate provides work to move that
// candidate forward.
func (machine *ThreeBracha) wakeSelection(schedule *dissy.Schedule, proposals map[dissy.ID]dissy.Body) bool {
	if machine.active {
		return true
	}
	needed := hasWork(machine.Messages, machine.wakeID(), machine.pending, proposals, machine.lastTime, parties())
	if needed {
		machine.active = true
		schedule.SendAll(parties(), machine.wakeID(), true)
	}
	return needed
}
