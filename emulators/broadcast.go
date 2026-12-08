// Package emulators supplies joint teaching services for in-memory executions.
// Their endpoints have ordinary local ports; scheduling chooses the offered
// deliveries instead of running a protocol StateMachine at each endpoint.
package emulators

import (
	"fmt"
	"maps"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// Broadcast is an honest, fixed-group send-all service. Publications may arrive
// in any order, independently at each recipient, including the sender itself.
// A sendall input stays on its sender's stream until the sender configures.
// Each recipient can receive those publications once it supplies its own config.
type Broadcast struct {
	// Fixed participant order from the first accepted config. Other callers must
	// supply that same list.
	parties []dissy.ID
	// Records which callers have supplied their local broadcast config.
	configured map[dissy.ID]bool
	// Last publication number allocated on each sender’s stream.
	counts map[dissy.ID]int
	// Publications with at least one recipient still to serve, including
	// unconfigured recipients.
	publications []*publication
	// Choice IDs used to resolve selections back to publication and recipient.
	deliveries map[string]delivery
	// Last choice ID allocated in this emulated session.
	next int
}

// publication identifies one sendall input on one sender's stream. Two equal
// bodies at different indices remain separate broadcasts.
type publication struct {
	// Original sender, history index and opaque body for this occurrence.
	input dissy.EmulatorInput
	// Publication number local to this sender, used to label its delivery arrows.
	mid dissy.ID
	// Stable menu entry IDs per recipient across successive menu queries.
	offered map[dissy.ID]string
	// Recipients that have already received this occurrence.
	delivered map[dissy.ID]bool
}

// delivery lets Activate resolve the scheduler's choice ID to a publication and
// its destination.
type delivery struct {
	// The particular occurrence of the sender’s input.
	publication *publication
	// Caller whose output port receives this occurrence when selected.
	receiver dissy.ID
}

// GetMenu consumes new publications from configured senders and requires an
// output at each configured recipient still owed that publication.
func (service *Broadcast) GetMenu(view *dissy.EmulatorView) dissy.EmulatorMenu {
	if service.configured == nil {
		service.configured = make(map[dissy.ID]bool)
		service.counts = make(map[dissy.ID]int)
		service.deliveries = make(map[string]delivery)
	}
	for _, party := range slices.Sorted(maps.Keys(view.Inputs)) {
		inputs := view.Inputs[party]
		if !service.configured[party] {
			config, ok := inputs.GetAs[broadcast.Config]("config")
			if !ok {
				continue
			}
			config.Check(party)
			if service.parties == nil {
				service.parties = slices.Clone(config.Parties)
			} else if !slices.Equal(service.parties, config.Parties) {
				panic(dissy.Violation{Message: "broadcast emulator participants must use the same fixed party list"})
			}
			service.configured[party] = true
		}
		for {
			index := view.InputIndex(party, "sendall")
			body, ok := inputs.Next("sendall")
			if !ok {
				break
			}
			input := dissy.EmulatorInput{Endpoint: dissy.Endpoint{SID: view.SID, Party: party}, MID: "sendall", Index: index, Body: body}
			service.counts[party]++
			service.publications = append(service.publications, &publication{
				input: input, mid: util.ToID(service.counts[party]),
				offered: make(map[dissy.ID]string), delivered: make(map[dissy.ID]bool),
			})
		}
	}
	// Iteration order is explicit: publication order, then configured party order.
	// FIFO autoplay can therefore choose the oldest offered decision.
	var menu dissy.EmulatorMenu
	pending := service.publications[:0]
	for _, publication := range service.publications {
		for _, receiver := range service.parties {
			if !service.configured[receiver] || publication.delivered[receiver] {
				continue
			}
			id := publication.offered[receiver]
			if id == "" {
				service.next++
				id = fmt.Sprintf("delivery%d", service.next)
				publication.offered[receiver] = id
				service.deliveries[id] = delivery{publication, receiver}
			}
			input := publication.input
			menu.Require(dissy.EmulatorDecision{
				ID: id, Kind: dissy.DeliverFromTo,
				From: input.Endpoint, To: dissy.Endpoint{SID: view.SID, Party: receiver},
				InputIndex: input.Index, MID: publication.mid, Body: input.Body,
			}, receiver)
		}
		if len(publication.delivered) != len(service.parties) {
			pending = append(pending, publication)
		}
	}
	service.publications = pending
	return menu
}

// Activate delivers one selected publication using the receiver's ordinary
// output schedule. Other recipients remain independently schedulable.
func (service *Broadcast) Activate(choice dissy.EmulatorChoice, schedule dissy.Schedules) {
	chosen, ok := service.deliveries[choice.ID]
	if !ok {
		panic(dissy.Violation{Message: "unknown broadcast emulator decision"})
	}
	input := chosen.publication.input
	schedule[chosen.receiver].Output("arrivals", broadcast.Arrival[dissy.Body]{
		Sender: input.Endpoint.Party, Body: input.Body,
	})
	chosen.publication.delivered[chosen.receiver] = true
	delete(service.deliveries, choice.ID)
}
