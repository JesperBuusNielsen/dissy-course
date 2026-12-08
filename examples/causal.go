package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// The same application can use each stream service. P1 asks a question; P2
// replies after seeing it. Causal makes every party output the question first.
type causalApplication struct {
	dissy.Ports
	started dissy.Once
	service dissy.ID
}

// Activate gives the communication child the participant list and lets P2
// answer after the question becomes visible to its application.
func (machine *causalApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("communication", machine.service)
		schedule.Input("communication", "config", broadcast.Config{Parties: []dissy.ID{"P1", "P2", "P3"}})
		if machine.Me() == "P1" {
			schedule.Input("communication", "sendall", "question")
		}
	}
	for arrival := range util.Outputs[broadcast.Arrival[string]](machine.Outputs, "communication", "arrivals") {
		schedule.Output("arrivals", arrival)
		if machine.Me() == "P2" && arrival.Sender == "P1" && arrival.Body == "question" {
			schedule.Input("communication", "sendall", "reply")
		}
	}
}
