package games

import (
	"fmt"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/causal"
	"github.com/JesperBuusNielsen/dissy-course/protocols/clocked"
)

// CausalTargetClock requires a particular publication, an observed causal
// wait at B, and eventual completion of the whole scripted execution.
func CausalTargetClock() Check {
	return func(view View) (bool, string) {
		state := observeCausalTarget(view)
		switch {
		case state.unavailable != "":
			return false, state.unavailable
		case state.wrongClock:
			return false, "C's reply has the wrong clock. Reset and make C publish reply with (A:2, B:0, C:1)."
		case state.invalidOutputs:
			return false, "The upper outputs differ from the four expected publications, each exactly once per party. Reset and try again."
		case !state.target:
			return false, "Make C publish reply with clock (A:2, B:0, C:1)."
		case !state.held:
			if state.replyOutput || state.predecessorsOutput {
				return false, "B has already output the reply or both A predecessors without the required wait. Reset and let B try the early reply while an A predecessor is still missing."
			}
			if state.arrived {
				return false, "The target reply has arrived at B. Step B's CausalDelivery while an A predecessor is still missing to observe the reply being held back."
			}
			return false, "The target clock was produced. Make the reply arrive at B before B has output both A messages, then step B's CausalDelivery."
		case !state.completed:
			return false, fmt.Sprintf("The target reply was held back at B. Finish all deliveries and actor steps: %d of 12 upper outputs are complete.", state.outputs)
		default:
			return true, "Good work! C produced the target clock, B held the early reply for its missing A predecessors, and all 12 upper outputs completed with no work left."
		}
	}
}

// CausalTargetClockProgress reconstructs every milestone from the current
// histories, so refreshes and later release preserve the observed wait.
func CausalTargetClockProgress(view View) []Milestone {
	state := observeCausalTarget(view)
	valid := state.unavailable == "" && !state.invalidOutputs
	return []Milestone{
		{Label: "Target clock produced", Complete: valid && !state.wrongClock && state.target},
		{Label: "Reply arrived and was held back", Complete: valid && !state.wrongClock && state.target && state.held},
		{Label: "Execution completed", Complete: valid && state.completed},
	}
}

// causalTargetObservation records the witnesses for C's stamped reply, its wait
// at B, and the final upper outputs.
type causalTargetObservation struct {
	unavailable        string
	target             bool
	wrongClock         bool
	arrived            bool
	held               bool
	replyOutput        bool
	predecessorsOutput bool
	invalidOutputs     bool
	outputs            int
	completed          bool
}

// observeCausalTarget reads C's publication, B's local history and the upper
// arrivals at all three parties to reconstruct this run's progress.
func observeCausalTarget(view View) causalTargetObservation {
	state := causalTargetObservation{}
	if view.Failure() != "" {
		state.unavailable = "The execution failed. Start a fresh attempt."
		return state
	}
	parties := []dissy.ID{"A", "B", "C"}
	endpoints := view.Endpoints()
	for _, party := range parties {
		if view.Corrupted(party) {
			state.unavailable = "Keep all three parties honest."
			return state
		}
	}
	for _, party := range parties {
		endpoint := dissy.Endpoint{SID: causalActivitySID, Party: party}
		if !slices.Contains(endpoints, endpoint) {
			state.unavailable = "Start all three parties, then choose the message deliveries."
			return state
		}
		history := view.History(endpoint)
		if party == "C" {
			for _, event := range history {
				if event.Kind != dissy.EventInput || event.From != endpoint ||
					event.To != (dissy.Endpoint{SID: causalActivitySID.Child("broadcast"), Party: party}) || event.MID != "sendall" {
					continue
				}
				message, ok := dissy.UnmarQ[causal.StampedMessage](event.Body)
				body, valid := dissy.UnmarQ[string](message.Body)
				if ok && valid && body == "reply" {
					if causalTargetClock(message.VC) {
						state.target = true
					} else {
						state.wrongClock = true
					}
				}
			}
		}
		if party == "B" {
			state.observeHold(history, endpoint)
		}
		seen := make(map[causalPublication]bool)
		for _, event := range history {
			if event.Kind != dissy.EventOutput || event.From != endpoint || event.MID != "arrivals" {
				continue
			}
			arrival, ok := causalUpperOutput(event, endpoint)
			publication := causalPublication{arrival.Sender, arrival.Body}
			if !ok || !causalTargetPublication(publication) || seen[publication] {
				state.invalidOutputs = true
				continue
			}
			seen[publication] = true
			state.outputs++
		}
	}
	state.completed = !state.invalidOutputs && state.outputs == 12 && view.Quiescent(causalActivitySID)
	return state
}

// causalTargetClock recognizes exactly the target vector, allowing missing
// components to represent zero.
func causalTargetClock(clock clocked.Clock) bool {
	if clock["A"] != 2 || clock["B"] != 0 || clock["C"] != 1 {
		return false
	}
	for party, count := range clock {
		if party != "A" && party != "B" && party != "C" && count != 0 {
			return false
		}
	}
	return true
}

// causalTargetPublication recognizes the four distinct publications in the
// exercise script.
func causalTargetPublication(publication causalPublication) bool {
	return publication == (causalPublication{"A", "m1"}) ||
		publication == (causalPublication{"A", "m2"}) ||
		publication == (causalPublication{"B", "noise"}) ||
		publication == (causalPublication{"C", "reply"})
}

// observeHold checks whether B completed an activation with the target reply
// available and an A predecessor still missing.
func (state *causalTargetObservation) observeHold(history []dissy.Event, endpoint dissy.Endpoint) {
	child := dissy.Endpoint{SID: causalActivitySID.Child("broadcast"), Party: endpoint.Party}
	m1, m2, checking := false, false, false
	finishActivation := func() {
		// Seeing an early lower output alone proves no wait. The whole next
		// activation must finish without the reply and with a missing cause.
		// If both causes were output in this activation, a later scan suffices.
		if checking && !state.replyOutput && (!m1 || !m2) {
			state.held = true
		}
	}
	for _, event := range history {
		if event.Kind == dissy.EventActivate {
			finishActivation()
			checking = state.arrived && !state.replyOutput && (!m1 || !m2)
		}
		if arrival, ok := causalUpperOutput(event, endpoint); ok {
			switch {
			case arrival.Sender == "A" && arrival.Body == "m1":
				m1 = true
			case arrival.Sender == "A" && arrival.Body == "m2":
				m2 = true
			case arrival.Sender == "C" && arrival.Body == "reply":
				state.replyOutput = true
			}
		}
		if event.Kind == dissy.EventOutput && event.From == child && event.To == endpoint && event.MID == "arrivals" {
			arrival, ok := dissy.UnmarQ[broadcast.Arrival[causal.StampedMessage]](event.Body)
			body, valid := dissy.UnmarQ[string](arrival.Body.Body)
			if ok && valid && arrival.Sender == "C" && body == "reply" && causalTargetClock(arrival.Body.VC) {
				state.arrived = true
			}
		}
	}
	// A View is a completed action boundary, including the final activation
	// in a history; a second activation marker is not required to close it.
	finishActivation()
	state.predecessorsOutput = m1 && m2
}
