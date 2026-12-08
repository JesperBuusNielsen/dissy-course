package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
)

var brachaParties = []dissy.ID{"P1", "P2", "P3", "P4"}

// brachaApplication is the base at each party in the broadcast exercises. The
// library chooses the child protocol and the factory supplies its designated
// sender.
type brachaApplication struct {
	dissy.Ports
	started      dissy.Once
	messageGiven dissy.Once
	sender       dissy.ID
	message      string
	protocol     dissy.ID
}

// Activate configures the broadcast child, supplies the message at the
// designated sender and observes local delivery.
func (machine *brachaApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("bracha1", machine.protocol)
		schedule.Input("bracha1", "sender", string(machine.sender))
		return
	}
	if machine.Me() == machine.sender && machine.messageGiven.First() {
		schedule.Input("bracha1", "msg", machine.message)
		return
	}
	if _, delivered := machine.Outputs.GetAsZ[string]("bracha1", "msg"); delivered {
		schedule.Terminate()
	}
}

// ConstructBrachaParties creates an honest four-party reliable broadcast.
func ConstructBrachaParties() []*dissy.Party {
	return constructBrachaParties(brachaParties, "Bracha4", "P1", "")
}

// ConstructBrachaPuzzleParties creates the missing-READY2 exercise with a
// manually controlled corrupt broadcaster P3.
func ConstructBrachaPuzzleParties() []*dissy.Party {
	return constructBrachaParties(brachaParties, "BadBracha4", "P3", "P3")
}

// ConstructBadBrachaParties creates BadBracha4 with corrupt sender P1. The
// same parties can be explored freely or given a learning activity by a driver.
func ConstructBadBrachaParties() []*dissy.Party {
	return constructBrachaParties(brachaParties, "BadBracha4", "P1", "P1")
}

// ConstructBracha32Parties uses threshold two throughout, with corrupt sender P1.
func ConstructBracha32Parties() []*dissy.Party {
	return constructBrachaParties([]dissy.ID{"P1", "P2", "P3"}, "Bracha32", "P1", "P1")
}

// ConstructBracha33Parties raises only the ECHO threshold to three. Sender P1
// is honest and P2 is corrupt, so the student can withhold P2's help.
func ConstructBracha33Parties() []*dissy.Party {
	return constructBrachaParties([]dissy.ID{"P1", "P2", "P3"}, "Bracha33", "P1", "P2")
}

// constructBrachaParties assembles the same parent application with the chosen
// broadcast implementation at each party. A designated corrupt party can be
// stepped manually.
func constructBrachaParties(participants []dissy.ID, protocol, sender, corrupt dissy.ID) []*dissy.Party {
	var parties []*dissy.Party
	for _, id := range participants {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *brachaApplication {
			return &brachaApplication{sender: sender, message: "hello", protocol: protocol}
		})
		switch {
		case id == corrupt:
			library.RegisterFactory(protocol, dissy.NewManualStateMachine)
		case protocol == "BadBracha4":
			library.Register[bracha.BadBracha4]()
		case protocol == "Bracha32":
			library.Register[bracha.Bracha32]()
		case protocol == "Bracha33":
			library.Register[bracha.Bracha33]()
		default:
			library.Register[bracha.Bracha4]()
		}
		party := dissy.NewParty(id)
		party.SetCorrupted(id == corrupt)
		party.SetLibrary(library)
		parties = append(parties, party)
	}
	return parties
}
