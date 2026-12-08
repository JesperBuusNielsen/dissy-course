package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/emulators"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
	"github.com/JesperBuusNielsen/dissy-course/protocols/svup"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// ConstructSVUPParties demonstrates one vote-update phase with a 2–2 split.
// An update is not a decision: the inner actor stays alive for later votes.
func ConstructSVUPParties() []*dissy.Party {
	return constructVoteParties("SVUP4", nil)
}

// ConstructABAParties repeats vote-update phases until the four honest parties
// decide, starting with the same 2–2 split as ConstructSVUPParties.
func ConstructABAParties() []*dissy.Party {
	return constructVoteParties("ABA4", nil)
}

// ConstructEmulatedSVUPParties uses the same SVUP code with joint ARB services
// in place of its eight Bracha children. Their deliveries remain schedulable.
func ConstructEmulatedSVUPParties() []*dissy.Party {
	return constructVoteParties("SVUP4", dissy.NewEmulator(func() dissy.Emulator { return &emulators.ARB{} }))
}

// ConstructFigureSVUPParties follows the split input 0,1,1,0 in Fig. 12.2.
// Only the inputs change; ordinary SVUP and schedulable ARB deliveries remain.
func ConstructFigureSVUPParties() []*dissy.Party {
	return constructVotePartiesWithInputs(
		[4]dissy.ID{"SVUP4", "SVUP4", "SVUP4", "SVUP4"},
		[4]util.Bit{0, 1, 1, 0},
		dissy.NewEmulator(func() dissy.Emulator { return &emulators.ARB{} }),
	)
}

// ConstructStableSVUPParties follows the stable input 0,0,1,0 in Fig. 12.3.
// Delaying a third V0 can let a party update before it later decides.
func ConstructStableSVUPParties() []*dissy.Party {
	return constructVotePartiesWithInputs(
		[4]dissy.ID{"SVUP4", "SVUP4", "SVUP4", "SVUP4"},
		[4]util.Bit{0, 0, 1, 0},
		dissy.NewEmulator(func() dissy.Emulator { return &emulators.ARB{} }),
	)
}

// ConstructBrokenCoinSVUPParties keeps the 0,0,1,1 inputs and emulated
// broadcasts. Only P1 and P2 have coins fixed to 0; P3 and P4 run ordinary SVUP4.
func ConstructBrokenCoinSVUPParties() []*dissy.Party {
	return constructVotePartiesWithProtocols(
		[4]dissy.ID{"BrokenCoinSVUP4", "BrokenCoinSVUP4", "SVUP4", "SVUP4"},
		dissy.NewEmulator(func() dissy.Emulator { return &emulators.ARB{} }),
	)
}

// ConstructEmulatedABAParties makes the same substitution throughout ABA's
// successive SVUP phases, with an independent joint service for every child SID.
func ConstructEmulatedABAParties() []*dissy.Party {
	return constructVoteParties("ABA4", dissy.NewEmulator(func() dissy.Emulator { return &emulators.ARB{} }))
}

// constructVoteParties gives all four parties the same protocol type for the
// split-vote example.
func constructVoteParties(protocol dissy.ID, binding *dissy.EmulatorBinding) []*dissy.Party {
	return constructVotePartiesWithProtocols([4]dissy.ID{protocol, protocol, protocol, protocol}, binding)
}

// constructVotePartiesWithProtocols keeps the input split fixed while allowing
// individual parties to run the broken-coin variant.
func constructVotePartiesWithProtocols(protocols [4]dissy.ID, binding *dissy.EmulatorBinding) []*dissy.Party {
	return constructVotePartiesWithInputs(protocols, [4]util.Bit{0, 0, 1, 1}, binding)
}

// constructVotePartiesWithInputs builds independent local actors for each party
// and optionally binds their broadcast children to a shared emulator for each
// SID.
func constructVotePartiesWithInputs(protocols [4]dissy.ID, votes [4]util.Bit, binding *dissy.EmulatorBinding) []*dissy.Party {
	var parties []*dissy.Party
	for i, id := range []dissy.ID{"P1", "P2", "P3", "P4"} {
		vote := votes[i]
		protocol := protocols[i]
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *voteApplication {
			return &voteApplication{protocol: protocol, vote: vote}
		})
		if binding == nil {
			library.Register[bracha.Bracha4]()
		} else {
			library.RegisterEmulator("Bracha4", binding)
		}
		library.Register[svup.SVUP4]()
		library.Register[svup.ABA4]()
		if protocol == "BrokenCoinSVUP4" {
			library.Register[svup.BrokenCoinSVUP4]()
		}
		party := dissy.NewParty(id)
		party.SetLibrary(library)
		parties = append(parties, party)
	}
	return parties
}

// voteApplication is the base caller for a voting example. It supplies this
// party's configured vote and exposes the child's updates and decision as root
// outputs.
type voteApplication struct {
	dissy.Ports
	// Library type bound to this party’s agreement child.
	protocol dissy.ID
	// Initial value supplied to that child by this caller.
	vote    util.Bit
	started dissy.Once
	// Guards forwarding the child’s update while the caller remains available for a decision.
	updated dissy.Once
}

// Activate starts the chosen agreement child, forwards an update once and ends
// the caller after a decision.
func (machine *voteApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("agreement", machine.protocol)
		schedule.Input("agreement", "vote", machine.vote)
		return
	}
	if b, ok := machine.Outputs.GetAs[util.Bit]("agreement", "update"); ok && machine.updated.First() {
		schedule.Output("update", b)
	}
	if b, ok := machine.Outputs.GetAs[util.Bit]("agreement", "decide"); ok {
		schedule.Output("decide", b)
		schedule.Terminate()
	}
}
