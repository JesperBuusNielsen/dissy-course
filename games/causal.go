package games

import (
	"fmt"
	"slices"
	"strings"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/causal"
)

const causalActivitySID dissy.SID = "/base/CausalDelivery"

// causalPublication identifies a scripted broadcast by its origin and body.
// These examples use distinct bodies at each sender.
type causalPublication struct {
	sender dissy.ID
	body   string
}

// CausalQueueDeadlock checks the promised upper outputs, not arrival order.
func CausalQueueDeadlock() Check {
	return causalStall([]causalPublication{{"A", "m1"}, {"A", "m2"}})
}

// CausalForgottenSendDeadlock requires the triggered second send as well as
// the initial publications before a missing output can be a winning witness.
func CausalForgottenSendDeadlock() Check {
	return causalStall([]causalPublication{{"A", "first"}, {"B", "continue"}, {"A", "second"}})
}

// causalStall checks that every scripted publication was supplied and that an
// honest receiver still lacks an output after the Causal subtree became
// quiescent.
func causalStall(want []causalPublication) Check {
	return func(view View) (bool, string) {
		if feedback := causalActivityReady(view); feedback != "" {
			return false, feedback
		}
		missing := 0
		for _, publication := range want {
			sender := dissy.Endpoint{SID: causalActivitySID, Party: publication.sender}
			given := false
			for _, event := range view.History(sender) {
				if event.Kind == dissy.EventInput && event.To == sender && event.MID == "sendall" {
					body, ok := dissy.UnmarQ[string](event.Body)
					given = given || (ok && body == publication.body)
				}
			}
			if !given {
				return false, "Let the bases supply all the messages, including any triggered reply."
			}
			for _, party := range []dissy.ID{"A", "B"} {
				endpoint := dissy.Endpoint{SID: causalActivitySID, Party: party}
				output := false
				for _, event := range view.History(endpoint) {
					arrival, ok := causalUpperOutput(event, endpoint)
					output = output || (ok && arrival.Sender == publication.sender && arrival.Body == publication.body)
				}
				if !output {
					missing++
				}
			}
		}
		if missing == 0 {
			return false, "Every message was output at both parties. Reset and try a different delivery order."
		}
		if !view.Quiescent(causalActivitySID) {
			return false, fmt.Sprintf("%d outputs are still owed. Finish the remaining deliveries and actor steps to demonstrate a deadlock.", missing)
		}
		return true, fmt.Sprintf("Good work! Liveness Preservation is broken: %d outputs are still owed, with no deliveries or actor steps left.", missing)
	}
}

// CausalHiddenDependency checks No unnecessary blocking in this fixed script.
// A's first publication is go; B's first is reply, after only go was output.
// These upper IO facts, not the stamps, establish reply's strict causal past.
// A silent activation with the arrived reply still pending is a local fixed
// point once its descendants are also idle. Existing action positions let us
// check that subtree boundary; its parent and siblings need not be idle.
// A later delivery releasing the message does not erase this historical witness.
func CausalHiddenDependency() Check {
	return func(view View) (bool, string) {
		if feedback := causalActivityReady(view); feedback != "" {
			return false, feedback
		}
		if !causalGoHasNoPredecessor(view) {
			return false, "Let A start by broadcasting go."
		}
		endpoint := dissy.Endpoint{SID: causalActivitySID, Party: "B"}
		child := dissy.Endpoint{SID: causalActivitySID.Child("broadcast"), Party: "B"}
		goOutput, extraOutput, eligibleInput, arrived := false, false, false, false
		delivered, sent := false, false
		history := view.History(endpoint)
		for index, event := range history {
			if event.Kind == dissy.EventActivate && arrived && eligibleInput && !delivered &&
				causalSilentActivation(history, index, endpoint) && causalSubtreeIdleDuring(view, endpoint, index) {
				return true, hiddenDependencySuccess
			}
			if arrival, ok := causalUpperOutput(event, endpoint); ok {
				switch {
				case arrival.Sender == "A" && arrival.Body == "go":
					goOutput = true
				case arrival.Sender == "B" && arrival.Body == "reply":
					delivered = true
				default:
					extraOutput = true
				}
			}
			if event.Kind == dissy.EventInput && event.To == endpoint && event.MID == "sendall" {
				body, ok := dissy.UnmarQ[string](event.Body)
				if ok && body == "reply" {
					eligibleInput = goOutput && !extraOutput && !sent
				}
				sent = true
			}
			if event.Kind == dissy.EventOutput && event.From == child && event.To == endpoint && event.MID == "arrivals" {
				arrival, ok := dissy.UnmarQ[broadcast.Arrival[causal.StampedMessage]](event.Body)
				body, valid := dissy.UnmarQ[string](arrival.Body.Body)
				if ok && valid && arrival.Sender == "B" && body == "reply" {
					arrived = true
				}
			}
		}
		return false, "Make B's own reply arrive after outputting only go, then finish the local steps of B's Causal actor and its descendants. Can the reply remain blocked without another arrival?"
	}
}

// The completed activation marker is followed by its contiguous records. If
// the next event is new ingress (or absent), the activation had no effects.
func causalSilentActivation(history []dissy.Event, index int, endpoint dissy.Endpoint) bool {
	if history[index].Kind != dissy.EventActivate {
		return false
	}
	if index+1 == len(history) {
		return true
	}
	next := history[index+1]
	return next.Kind == dissy.EventActivate || next.To == endpoint && next.From != endpoint
}

// Find a completed action boundary during this silent interval at which every
// non-emulated actor in the protocol's local subtree is idle. Parent and sibling
// work cannot excuse an owed output. This is deliberately restricted to
// these honest, non-crashing activity histories. Positions are observed action
// numbers, not timeouts; equal positions never imply an intermediate boundary.
func causalSubtreeIdleDuring(view View, blocked dissy.Endpoint, index int) bool {
	timeline, ok := view.(TimelineView)
	if !ok {
		return false
	}
	positions := timeline.HistoryPositions(blocked)
	if len(positions) != len(view.History(blocked)) || index >= len(positions) {
		return false
	}
	start := positions[index]
	var histories [][]dissy.Event
	var actions [][]uint64
	cuts := []uint64{start}
	for _, endpoint := range view.Endpoints() {
		inSubtree := endpoint.SID == blocked.SID || strings.HasPrefix(string(endpoint.SID), string(blocked.SID)+"/")
		if endpoint.Party != blocked.Party || !inSubtree || timeline.Emulated(endpoint) {
			continue
		}
		history, positions := view.History(endpoint), timeline.HistoryPositions(endpoint)
		if len(history) == 0 || len(history) != len(positions) {
			return false
		}
		histories, actions = append(histories, history), append(actions, positions)
		for i, event := range history {
			if event.Kind == dissy.EventActivate {
				cuts = append(cuts, positions[i])
			}
		}
	}
	for _, cut := range cuts {
		if cut < start || index+1 < len(positions) && cut >= positions[index+1] {
			continue
		}
		idle := true
		for actor, history := range histories {
			last := -1
			for i, position := range actions[actor] {
				if position <= cut {
					last = i
				}
			}
			// Effects make an actor stepable again; incoming events wake it.
			// Only a final silent activation establishes idleness here.
			if last < 0 || history[last].Kind != dissy.EventActivate {
				idle = false
				break
			}
		}
		if idle {
			return true
		}
	}
	return false
}

// causalGoHasNoPredecessor checks that A supplied go before receiving any upper
// output, as required by this exercise's argument about causal order.
func causalGoHasNoPredecessor(view View) bool {
	endpoint := dissy.Endpoint{SID: causalActivitySID, Party: "A"}
	for _, event := range view.History(endpoint) {
		if _, ok := causalUpperOutput(event, endpoint); ok {
			return false
		}
		if event.Kind == dissy.EventInput && event.To == endpoint && event.MID == "sendall" {
			body, ok := dissy.UnmarQ[string](event.Body)
			return ok && body == "go"
		}
	}
	return false
}

const hiddenDependencySuccess = "Good work! No unnecessary blocking was violated: B's reply had arrived and its only strict causal predecessor, go, had been output, but B's Causal actor had not output the reply and neither it nor its descendants had an enabled local step. Further deliveries can release it; this is not a global deadlock."

// causalActivityReady reports what prevents a two-party check from inspecting
// this run, or an empty string when both honest endpoints are present.
func causalActivityReady(view View) string {
	if view.Failure() != "" {
		return "The execution failed. Start a fresh attempt."
	}
	for _, party := range []dissy.ID{"A", "B"} {
		if view.Corrupted(party) {
			return "Keep both parties honest."
		}
		endpoint := dissy.Endpoint{SID: causalActivitySID, Party: party}
		if !slices.Contains(view.Endpoints(), endpoint) {
			return "Start both parties, then choose the message deliveries."
		}
	}
	return ""
}

// causalUpperOutput recognizes an arrival emitted by the selected Causal actor
// on its parent-facing stream.
func causalUpperOutput(event dissy.Event, endpoint dissy.Endpoint) (broadcast.Arrival[string], bool) {
	if event.Kind != dissy.EventOutput || event.From != endpoint || event.MID != "arrivals" {
		return broadcast.Arrival[string]{}, false
	}
	return dissy.UnmarQ[broadcast.Arrival[string]](event.Body)
}
