package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/emulators"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/causal"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// This application uses CausalDelivery's native broadcast interface. Every
// party sees both publications, including its own; only B answers A's question.
type causalQuestionReplyApplication struct {
	dissy.Ports
	started dissy.Once
	replied dissy.Once
}

// Activate lets A ask and B respond through the causal service. Each root
// forwards what its child has actually delivered.
func (machine *causalQuestionReplyApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("CausalDelivery", "CausalDelivery")
		schedule.Input("CausalDelivery", "config", broadcast.Config{Parties: []dissy.ID{"A", "B", "C"}})
		if machine.Me() == "A" {
			schedule.Input("CausalDelivery", "sendall", chickenQuestion)
		}
	}
	for arrival := range util.Outputs[broadcast.Arrival[string]](machine.Outputs, "CausalDelivery", "arrivals") {
		schedule.Output("arrivals", arrival)
		if machine.Me() == "B" && arrival.Sender == "A" && arrival.Body == chickenQuestion && machine.replied.First() {
			schedule.Input("CausalDelivery", "sendall", chickenReply)
		}
	}
}

// ConstructCausalQuestionReplyParties parallels the ordinary-channel exercise,
// now letting CausalDelivery hold an early reply until its question is output.
// The passive Broadcast emulator keeps delivery choices visible without adding
// channel actors. Its binding is shared only within this fresh execution.
func ConstructCausalQuestionReplyParties() []*dissy.Party {
	binding := dissy.NewEmulator(func() dissy.Emulator { return &emulators.Broadcast{} })
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"A", "B", "C"} {
		library := dissy.NewLibrary()
		library.Register[causalQuestionReplyApplication]("base")
		library.Register[causal.CausalDelivery]()
		library.RegisterEmulator("Broadcast", binding)
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
