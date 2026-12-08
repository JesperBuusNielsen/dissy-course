package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/emulators"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/causal"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// causalHeadOnlyApplication is the two-party caller used to expose
// head-of-queue blocking.
type causalHeadOnlyApplication struct {
	dissy.Ports
	started dissy.Once
}

// Activate gives the child two publications at A and forwards the upper
// deliveries from both parties.
func (machine *causalHeadOnlyApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("CausalDelivery", "CausalDelivery")
		schedule.Input("CausalDelivery", "config", broadcast.Config{Parties: []dissy.ID{"A", "B"}})
		if machine.Me() == "A" {
			schedule.Input("CausalDelivery", "sendall", "m1")
			schedule.Input("CausalDelivery", "sendall", "m2")
		}
	}
	for arrival := range util.Outputs[broadcast.Arrival[dissy.Body]](machine.Outputs, "CausalDelivery", "arrivals") {
		schedule.Output("arrivals", arrival)
	}
}

// ConstructCausalHeadOnlyParties exposes the deliberate head-of-queue mistake
// through two honest parties and the ordinary unordered Broadcast emulator.
// FIFO delivery completes; reversing A's publications at B blocks its queue.
func ConstructCausalHeadOnlyParties() []*dissy.Party {
	binding := dissy.NewEmulator(func() dissy.Emulator { return &emulators.Broadcast{} })
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"A", "B"} {
		library := dissy.NewLibrary()
		library.Register[causalHeadOnlyApplication]("base")
		library.Register[causal.HeadOnlyDelivery]("CausalDelivery")
		library.RegisterEmulator("Broadcast", binding)
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
