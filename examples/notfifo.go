package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/fifo"
)

// ConstructNotFIFOParties reuses the four-transaction FIFO application, with a
// deliberately unordered receiver registered under its existing FIFOR name.
// P2's result is false if the chosen run delivered the transactions out of order.
func ConstructNotFIFOParties() []*dissy.Party {
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"P1", "P2"} {
		library := dissy.NewLibrary()
		library.Register[fifoApplication]("base")
		library.Register[fifo.FIFOS]()
		library.Register[fifo.NotFIFOR]("FIFOR")
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
