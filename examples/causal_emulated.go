package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/emulators"
	"github.com/JesperBuusNielsen/dissy-course/protocols/causal"
)

// ConstructEmulatedCausalParties keeps the causal algorithm and application,
// replacing only the Broadcast library entry. A fresh binding belongs to this
// one execution and is shared by its parties; each SID gets its own service.
func ConstructEmulatedCausalParties() []*dissy.Party {
	broadcast := dissy.NewEmulator(func() dissy.Emulator { return &emulators.Broadcast{} })
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"P1", "P2", "P3"} {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *causalApplication {
			return &causalApplication{service: "CausalDelivery"}
		})
		library.Register[causal.CausalDelivery]()
		library.RegisterEmulator("Broadcast", broadcast)
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
