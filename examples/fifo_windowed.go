package examples

import (
	"fmt"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/fifo"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// WindowedFIFOMessageCount spans ten complete receive windows in the example.
const WindowedFIFOMessageCount = 100

// windowedFIFOApplication exercises several receive windows. Payloads are
// strings for this application; neither channel endpoint inspects their type.
type windowedFIFOApplication struct {
	dissy.Ports
	started  dissy.Once
	received int
	failed   bool
}

// Activate submits the hundred-message input stream at P1. P2 forwards the
// actual outputs and reports whether they came in order.
func (machine *windowedFIFOApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		switch machine.Me() {
		case "P1":
			schedule.Type("fifo", "FIFOS")
			schedule.Input("fifo", "peer", "P2")
			for number := 1; number <= WindowedFIFOMessageCount; number++ {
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
		machine.failed = machine.failed || body != fmt.Sprintf("m%d", machine.received)
		schedule.Output("incoming", body)
		if machine.received == WindowedFIFOMessageCount {
			schedule.Output("result", !machine.failed)
			schedule.Terminate()
			return
		}
	}
}

// ConstructWindowedFIFOParties creates the hundred-message reference example.
// The caller selects its transport and scheduler; replacing the FIFOR library
// binding selects another receiver with the same application interface.
func ConstructWindowedFIFOParties() []*dissy.Party {
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"P1", "P2"} {
		library := dissy.NewLibrary()
		library.Register[windowedFIFOApplication]("base")
		library.Register[fifo.FIFOS]()
		library.Register[fifo.WindowedFIFOR]("FIFOR")
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
