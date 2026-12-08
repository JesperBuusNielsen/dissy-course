package explorers

import (
	"fmt"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/webui"
)

// InitialSetup fixes an activity's starting state, independently of its view
// defaults and pure game checker. Most activities start before any activation.
func InitialSetup(id string) webui.ExecutionSetup {
	if id == "causal-forgotten-sends" {
		return prepareForgottenSends
	}
	return nil
}

// prepareForgottenSends advances the two publishers into the exercise’s starting
// position and leaves the learner to choose the deliveries.
func prepareForgottenSends(parties []*dissy.Party, scheduler *dissy.Scheduler) error {
	// Make first available before continue, without delivering either. This is
	// the puzzle's initial schedule, not a dependency between the two broadcasts:
	// B still publishes independently with clock (B:1).
	for _, id := range []dissy.ID{"A", "B"} {
		var party *dissy.Party
		for _, candidate := range parties {
			if candidate.Me() == id {
				party = candidate
				break
			}
		}
		if party == nil {
			return fmt.Errorf("forgotten-sends setup requires party %s", id)
		}
		for _, sid := range []dissy.SID{"/base", "/base/CausalDelivery"} {
			if err := scheduler.Execute(dissy.Action{Kind: dissy.ActionStep, Party: id, SID: sid}); err != nil {
				return fmt.Errorf("prepare %s%s: %w", id, sid, err)
			}
		}
		if party.PersistenceEnabled() {
			// Wait for actual durability and emulator admission, not a timeout.
			// Otherwise concurrent disk writes can offer continue before first.
			if _, err := party.Snapshot(); err != nil {
				return fmt.Errorf("persist %s setup: %w", id, err)
			}
		}
	}
	return nil
}
