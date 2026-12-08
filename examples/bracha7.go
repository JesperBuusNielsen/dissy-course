package examples

import (
	"bytes"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
)

// bracha7Application is the seven-party exercise's base actor. Its root outputs
// expose the child's actual body and the result of the application's check.
type bracha7Application struct {
	dissy.Ports
	started      dissy.Once
	messageGiven dissy.Once
}

// Activate supplies the sender at all parties and the message at P1, then
// checks the local child's output.
func (machine *bracha7Application) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("bracha1", "Bracha7")
		schedule.Input("bracha1", "sender", dissy.ID("P1"))
		return
	}
	if machine.Me() == "P1" && machine.messageGiven.First() {
		schedule.Input("bracha1", "msg", "hello")
		return
	}
	if body, available := machine.Outputs.Get("bracha1", "msg"); available {
		schedule.Output("msg", body)
		schedule.Output("result", bytes.Equal(body, dissy.Body(`"hello"`)))
		schedule.Terminate()
	}
}

// ConstructBracha7Parties creates seven honest parties broadcasting "hello"
// from P1. The application exposes each actual opaque output as root "msg";
// "result" reports whether it equals P1's input in this demonstration.
// The caller attaches the transport and scheduler.
func ConstructBracha7Parties() []*dissy.Party {
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"P1", "P2", "P3", "P4", "P5", "P6", "P7"} {
		library := dissy.NewLibrary()
		library.Register[bracha7Application]("base")
		library.Register[bracha.Bracha7]()
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
