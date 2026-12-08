package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/emulators"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/causal"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// causalEarlyMergeApplication is the base at A and B in the invented-dependency
// exercise. B replies after its parent-facing stream reveals go.
type causalEarlyMergeApplication struct {
	dissy.Ports
	started dissy.Once
	replied dissy.Once
}

// Activate lets A publish three bodies and B respond to the first, exposing the
// local application order in each root's arrivals.
func (machine *causalEarlyMergeApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("CausalDelivery", "CausalDelivery")
		schedule.Input("CausalDelivery", "config", broadcast.Config{Parties: []dissy.ID{"A", "B"}})
		if machine.Me() == "A" {
			schedule.Input("CausalDelivery", "sendall", "go")
			schedule.Input("CausalDelivery", "sendall", "m1")
			schedule.Input("CausalDelivery", "sendall", "m2")
		}
	}
	for arrival := range util.Outputs[broadcast.Arrival[string]](machine.Outputs, "CausalDelivery", "arrivals") {
		schedule.Output("arrivals", arrival)
		if machine.Me() == "B" && arrival.Sender == "A" && arrival.Body == "go" && machine.replied.First() {
			schedule.Input("CausalDelivery", "sendall", "reply")
		}
	}
}

// ConstructCausalEarlyMergeParties exposes avoidable waiting caused by importing
// a hidden arrival into the sending clock. B answers go once; delivering m2
// before go, while withholding m1, makes its reply depend on both hidden sends.
func ConstructCausalEarlyMergeParties() []*dissy.Party {
	return constructCausalEarlyMergeParties(func() dissy.StateMachine {
		return &causal.EarlyMergeDelivery{}
	})
}

// constructCausalEarlyMergeParties runs the same script and emulated broadcast
// with the supplied delivery implementation so tests can compare the two
// behaviors.
func constructCausalEarlyMergeParties(delivery func() dissy.StateMachine) []*dissy.Party {
	binding := dissy.NewEmulator(func() dissy.Emulator { return &emulators.Broadcast{} })
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"A", "B"} {
		library := dissy.NewLibrary()
		library.Register[causalEarlyMergeApplication]("base")
		library.RegisterFactory("CausalDelivery", delivery)
		library.RegisterEmulator("Broadcast", binding)
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
