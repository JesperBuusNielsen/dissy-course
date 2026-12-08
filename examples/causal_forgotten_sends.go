package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/emulators"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/causal"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// causalForgottenSendsApplication is the root script that triggers a second
// publication at A when B's continue arrives.
type causalForgottenSendsApplication struct {
	dissy.Ports
	started dissy.Once
	second  dissy.Once
}

// Activate supplies the initial publications and observes the child outputs
// that trigger A's second send.
func (machine *causalForgottenSendsApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("CausalDelivery", "CausalDelivery")
		schedule.Input("CausalDelivery", "config", broadcast.Config{Parties: []dissy.ID{"A", "B"}})
		if machine.Me() == "A" {
			schedule.Input("CausalDelivery", "sendall", "first")
		} else {
			schedule.Input("CausalDelivery", "sendall", "continue")
		}
	}
	for arrival := range util.Outputs[broadcast.Arrival[string]](machine.Outputs, "CausalDelivery", "arrivals") {
		schedule.Output("arrivals", arrival)
		if machine.Me() == "A" && arrival.Sender == "B" && arrival.Body == "continue" && machine.second.First() {
			schedule.Input("CausalDelivery", "sendall", "second")
		}
	}
}

// ConstructCausalForgottenSendsParties exposes the lost-publication-number bug.
// The browser prepares A's first before B's continue, so oldest-offered delivery
// completes. Delivering continue before A's first self-copy instead lets A's
// second publication reuse the first publication's sequence number.
func ConstructCausalForgottenSendsParties() []*dissy.Party {
	return constructCausalForgottenSendsParties(func() dissy.StateMachine {
		return &causal.ForgottenSendsDelivery{}
	})
}

// constructCausalForgottenSendsParties binds the supplied delivery
// implementation beneath the same two scripted callers.
func constructCausalForgottenSendsParties(delivery func() dissy.StateMachine) []*dissy.Party {
	binding := dissy.NewEmulator(func() dissy.Emulator { return &emulators.Broadcast{} })
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"A", "B"} {
		library := dissy.NewLibrary()
		library.Register[causalForgottenSendsApplication]("base")
		library.RegisterFactory("CausalDelivery", delivery)
		library.RegisterEmulator("Broadcast", binding)
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
