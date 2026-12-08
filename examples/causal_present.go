package examples

import dissy "github.com/JesperBuusNielsen/dissy-course"

// A local event in Fig. 5.1: either send a named message to its recipients,
// or wait for the next message from its sender.
type causalPresentEvent struct {
	mid  dissy.ID
	from dissy.ID
	to   []dissy.ID
}

// causalPresentSend describes one scripted send of the same named body to its
// listed recipients.
func causalPresentSend(mid dissy.ID, to ...dissy.ID) causalPresentEvent {
	return causalPresentEvent{mid: mid, to: to}
}

// causalPresentReceive describes a wait for a particular sender and message in
// the local script.
func causalPresentReceive(from, mid dissy.ID) causalPresentEvent {
	return causalPresentEvent{mid: mid, from: from}
}

// The order on each line is the local order in the book's Fig. 5.1. A send
// may have several recipients, all receiving the same MID and string body.
// Opening only the next listen preserves the drawn receive order, whichever
// currently available delivery the lecturer selects.
var causalPresentScripts = map[dissy.ID][]causalPresentEvent{
	"P1": {
		causalPresentSend("m1", "P2", "P3"),
		causalPresentSend("m2", "P3"),
		causalPresentReceive("P2", "m5"),
		causalPresentReceive("P3", "m10"),
		causalPresentSend("m3", "P2"),
		causalPresentReceive("P2", "m7"),
		causalPresentReceive("P4", "m15"),
		causalPresentSend("m4", "P2", "P4"),
	},
	"P2": {
		causalPresentSend("m5", "P1"),
		causalPresentReceive("P1", "m1"),
		causalPresentSend("m6", "P3"),
		causalPresentReceive("P3", "m10"),
		causalPresentReceive("P3", "m9"),
		causalPresentReceive("P3", "m11"),
		causalPresentSend("m7", "P1"),
		causalPresentReceive("P1", "m3"),
		causalPresentSend("m8", "P3"),
		causalPresentReceive("P3", "m12"),
		causalPresentReceive("P1", "m4"),
	},
	"P3": {
		causalPresentSend("m9", "P2", "P4"),
		causalPresentSend("m10", "P1", "P2"),
		causalPresentReceive("P2", "m6"),
		causalPresentReceive("P4", "m13"),
		causalPresentSend("m11", "P2", "P4"),
		causalPresentReceive("P1", "m1"),
		causalPresentSend("m12", "P2", "P4"),
		causalPresentReceive("P4", "m15"),
		causalPresentReceive("P1", "m2"),
		causalPresentReceive("P2", "m8"),
	},
	"P4": {
		causalPresentReceive("P5", "m16"),
		causalPresentReceive("P3", "m9"),
		causalPresentSend("m13", "P3", "P5"),
		causalPresentSend("m14", "P5"),
		causalPresentReceive("P3", "m11"),
		causalPresentSend("m15", "P1", "P3", "P5"),
		causalPresentReceive("P5", "m17"),
		causalPresentReceive("P3", "m12"),
		causalPresentReceive("P5", "m18"),
		causalPresentReceive("P1", "m4"),
	},
	"P5": {
		causalPresentSend("m16", "P4"),
		causalPresentReceive("P4", "m13"),
		causalPresentSend("m17", "P4"),
		causalPresentReceive("P4", "m15"),
		causalPresentSend("m18", "P4"),
		causalPresentReceive("P4", "m14"),
	},
}

// causalPresentApplication executes the figure's script at one party. next
// indexes its next local event, and waiting records that the listen for that
// event is already open.
type causalPresentApplication struct {
	dissy.Ports
	next    int
	waiting bool
}

// Activate issues consecutive sends until the next receive blocks. When the
// matching message arrives, the script can continue from that event.
func (machine *causalPresentApplication) Activate(schedule *dissy.Schedule) {
	events := causalPresentScripts[machine.Me()]
	for machine.next < len(events) {
		event := events[machine.next]
		if event.from != "" {
			if !machine.waiting {
				schedule.Listen(event.from, event.mid)
				machine.waiting = true
				return
			}
			if _, arrived := machine.Messages.Get(event.from, event.mid); !arrived {
				return
			}
			machine.waiting = false
		} else {
			schedule.SendAll(event.to, event.mid, string(event.mid))
		}
		machine.next++
	}
}

// ConstructCausalPresentParties reproduces Fig. 5.1 using ordinary sends and
// listens: five root actors, eighteen named messages and twenty-seven copies.
// The completed run stays available for rearranging its causal relationships.
func ConstructCausalPresentParties() []*dissy.Party {
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"P1", "P2", "P3", "P4", "P5"} {
		library := dissy.NewLibrary()
		library.Register[causalPresentApplication]("base")
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
