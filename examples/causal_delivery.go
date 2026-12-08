package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/buffered"
	"github.com/JesperBuusNielsen/dissy-course/protocols/causal"
)

// ConstructCausalDeliveryParties runs the question/reply application over
// causal broadcast, leaving Scheduler and Transport selection to the launcher.
// DISSYF NAMEDPATH CausalDeliveryParties
func ConstructCausalDeliveryParties() []*dissy.Party {
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"P1", "P2", "P3"} {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *causalApplication {
			return &causalApplication{service: "CausalDelivery"}
		})
		library.Register[causal.CausalDelivery]()
		library.Register[broadcast.PlainBroadcast]("Broadcast")
		library.Register[buffered.BufferedChannel]()
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
