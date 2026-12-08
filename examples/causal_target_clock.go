package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/emulators"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/causal"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// causalTargetClockApplication is the base script for the three-party
// vector-clock exercise. Traffic at B is independent of A's publications until
// deliveries connect them.
type causalTargetClockApplication struct {
	dissy.Ports
	started dissy.Once
	replied dissy.Once
}

// Activate supplies the initial messages and triggers C's reply from a local
// output. The delivery schedule determines the clock on that reply.
func (machine *causalTargetClockApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("CausalDelivery", "CausalDelivery")
		schedule.Input("CausalDelivery", "config", broadcast.Config{Parties: []dissy.ID{"A", "B", "C"}})
		switch machine.Me() {
		case "A":
			schedule.Input("CausalDelivery", "sendall", "m1")
			schedule.Input("CausalDelivery", "sendall", "m2")
		case "B":
			schedule.Input("CausalDelivery", "sendall", "noise")
		}
	}
	for arrival := range util.Outputs[broadcast.Arrival[string]](machine.Outputs, "CausalDelivery", "arrivals") {
		schedule.Output("arrivals", arrival)
		if machine.Me() == "C" && arrival.Sender == "A" && arrival.Body == "m2" && machine.replied.First() {
			schedule.Input("CausalDelivery", "sendall", "reply")
		}
	}
}

// ConstructCausalTargetClockParties lets delivery choices determine whether C's
// reply includes B's independent noise. Its reply can then arrive at B before
// A's two predecessors, where correct causal delivery retains it until ready.
func ConstructCausalTargetClockParties() []*dissy.Party {
	binding := dissy.NewEmulator(func() dissy.Emulator { return &emulators.Broadcast{} })
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"A", "B", "C"} {
		library := dissy.NewLibrary()
		library.Register[causalTargetClockApplication]("base")
		library.Register[causal.CausalDelivery]()
		library.RegisterEmulator("Broadcast", binding)
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
