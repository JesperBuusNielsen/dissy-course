package examples

import (
	"fmt"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/fifo"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// fifoMessageApplication keeps browser timelines small. The book's separate
// fifoApplication sends and checks four structured transactions.
type fifoMessageApplication struct {
	dissy.Ports
	started dissy.Once
	// Count of local child outputs consumed at P2.
	received int
	// Remembers any ordering error until the final result is reported.
	failed bool
	// Message count supplied by the example constructor. Zero selects the five-message script.
	count int
}

// Activate supplies short numbered bodies at P1 and checks the FIFO child's
// output order at P2. The same parent can run with either receiver.
func (machine *fifoMessageApplication) Activate(schedule *dissy.Schedule) {
	count := machine.count
	if count == 0 {
		count = 5
	}
	if machine.started.First() {
		switch machine.Me() {
		case "P1":
			schedule.Type("fifo", "FIFOS")
			schedule.Input("fifo", "peer", "P2")
			for number := 1; number <= count; number++ {
				schedule.Input("fifo", "outgoing", fmt.Sprintf("m%d", number))
			}
		case "P2":
			schedule.Type("fifo", "FIFOR")
			schedule.Input("fifo", "peer", "P1")
		}
		return
	}

	if machine.Me() != "P2" {
		return
	}
	for body := range util.Outputs[string](machine.Outputs, "fifo", "incoming") {
		machine.received++
		if body != fmt.Sprintf("m%d", machine.received) {
			machine.failed = true
		}
		if machine.received == count {
			schedule.Output("result", !machine.failed)
			schedule.Terminate()
			return
		}
	}
}

// ConstructFIFOMessageParties sends m1 through m4 over the ordinary FIFO
// protocol. The caller selects the transport and scheduler.
func ConstructFIFOMessageParties() []*dissy.Party {
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"P1", "P2"} {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *fifoMessageApplication {
			return &fifoMessageApplication{count: 4}
		})
		library.Register[fifo.FIFOS]()
		library.Register[fifo.FIFOR]()
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}

// ConstructNotFIFOMessageParties uses a five-message application with
// NotFIFOR. P2's result reports whether this run preserved the message order.
func ConstructNotFIFOMessageParties() []*dissy.Party {
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"P1", "P2"} {
		library := dissy.NewLibrary()
		library.Register[fifoMessageApplication]("base")
		library.Register[fifo.FIFOS]()
		library.Register[fifo.NotFIFOR]("FIFOR")
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}

// ConstructNotFIFO2143Parties sends exactly m1 through m4 for the interaction
// challenge. It uses the ordinary unordered receiver; the game checks its
// actual output order, independently of the application's FIFO result.
func ConstructNotFIFO2143Parties() []*dissy.Party {
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"P1", "P2"} {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *fifoMessageApplication {
			return &fifoMessageApplication{count: 4}
		})
		library.Register[fifo.FIFOS]()
		library.Register[fifo.NotFIFOR]("FIFOR")
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
