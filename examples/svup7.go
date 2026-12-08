package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
	"github.com/JesperBuusNielsen/dissy-course/protocols/svup"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// ConstructSVUP7Parties demonstrates one seven-party vote-update phase with
// inputs 0,0,0,0,1,1,1. Both voting stages use the ordinary Bracha7 protocol.
// The base forwards update and decide outputs; the caller supplies scheduling
// and transport. This split can update but cannot decide in one phase.
func ConstructSVUP7Parties() []*dissy.Party {
	inputs := []util.Bit{0, 0, 0, 0, 1, 1, 1}
	var parties []*dissy.Party
	for i, id := range []dissy.ID{"P1", "P2", "P3", "P4", "P5", "P6", "P7"} {
		vote := inputs[i]
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *voteApplication {
			return &voteApplication{protocol: "SVUP7", vote: vote}
		})
		library.Register[bracha.Bracha7]()
		library.Register[svup.SVUP7]()
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
