// Package examples assembles teaching executions. Each party starts at its local base actor.
// The same constructors can be used by a browser interaction, a command-line
// demonstration or a test. The caller chooses how to schedule the parties.
package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/fifo"
)

// transaction is the application payload in the book's FIFO example. The root
// at P1 submits four to its FIFO child, and the root at P2 checks their order.
// The channel handles their opaque bodies.
// DISSYF SNIPPET FIFOBASE BEGIN
type transaction struct {
	FromAccount string `json:"fromAccount"`
	ToAccount   string `json:"toAccount"`
	Amount      int    `json:"amount"`
}

type fifoApplication struct {
	dissy.Ports
	started  dissy.Once
	received int
	failed   bool
}

func (machine *fifoApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		switch machine.Me() {
		case "P1":
			schedule.Type("fifo", "FIFOS")
			schedule.Input("fifo", "peer", "P2")
			for amount := 1; amount <= 4; amount++ {
				schedule.Input("fifo", "outgoing", transaction{
					FromAccount: "Alice",
					ToAccount:   "Bob",
					Amount:      amount,
				})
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
	for value, ok := machine.Outputs.NextAs[transaction]("fifo", "incoming"); ok; value, ok = machine.Outputs.NextAs[transaction]("fifo", "incoming") {
		machine.received++
		want := transaction{FromAccount: "Alice", ToAccount: "Bob", Amount: machine.received}
		if value != want {
			machine.failed = true
		}
		if machine.received == 4 {
			schedule.Output("result", !machine.failed)
			schedule.Terminate()
			return
		}
	}
}

// DISSYF SNIPPET FIFOBASE END

// ConstructFIFOParties creates fresh libraries and two Parties, with root Actors
// ready to start the same four-transaction example under any scheduler.
// The caller attaches a Transport and Scheduler before taking the first Step.
// DISSYF SNIPPET THELIBRARY BEGIN
func ConstructFIFOParties() []*dissy.Party {
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"P1", "P2"} {
		library := dissy.NewLibrary()
		library.Register[fifoApplication]("base")
		library.Register[fifo.FIFOS]()
		library.Register[fifo.FIFOR]()
		party := dissy.NewParty(id, library)
		parties = append(parties, party)
	}
	return parties
}

// DISSYF SNIPPET THELIBRARY END
