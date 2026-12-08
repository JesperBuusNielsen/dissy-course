package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/emulators"
)

// ConstructARBParties replaces Bracha4 with its joint emulator, keeping the
// same application and ordinary sender/msg interface at all four parties.
func ConstructARBParties() []*dissy.Party { return constructARBParties("") }

// ConstructCorruptARBParties lets the scheduler choose a corrupt sender's
// first honest output. Its value fixes every later honest output.
func ConstructCorruptARBParties() []*dissy.Party { return constructARBParties("P1") }

// constructARBParties gives all four parties in this run one emulator binding,
// so their endpoints share one ARB instance for each broadcast session.
func constructARBParties(corrupt dissy.ID) []*dissy.Party {
	binding := dissy.NewEmulator(func() dissy.Emulator { return &emulators.ARB{} })
	var parties []*dissy.Party
	for _, id := range brachaParties {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *brachaApplication {
			return &brachaApplication{sender: "P1", message: "hello", protocol: "Bracha4"}
		})
		library.RegisterEmulator("Bracha4", binding)
		party := dissy.NewParty(id)
		party.SetCorrupted(id == corrupt)
		party.SetLibrary(library)
		parties = append(parties, party)
	}
	return parties
}
