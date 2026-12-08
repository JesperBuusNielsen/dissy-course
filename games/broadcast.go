package games

import (
	"bytes"
	"fmt"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// BroadcastCompletion checks the broadcast's own input/output interface in one
// session. Completion means output, not Actor.Terminate or an idle Scheduler.
func BroadcastCompletion(sid dissy.SID, parties []dissy.ID, sender dissy.ID) Check {
	parties = slices.Clone(parties)
	return func(view View) (bool, string) {
		state, valid := inspectBroadcast(view, sid, parties, sender)
		if !valid || !state.allConfigured {
			return false, "Start the broadcast at every honest party."
		}
		input, given := portValue(view.History(dissy.Endpoint{SID: sid, Party: sender}), dissy.EventInput, dissy.Endpoint{SID: sid, Party: sender}, "msg")
		if view.Corrupted(sender) || !given {
			return false, "The honest sender must receive its broadcast input."
		}
		for _, value := range state.outputs {
			if !bytes.Equal(value, input) {
				return false, "An honest party output a value different from the sender's input."
			}
		}
		if len(state.outputs) != state.honest {
			return false, fmt.Sprintf("%d of %d honest parties have output. Keep running the broadcast.", len(state.outputs), state.honest)
		}
		return true, "Good work! Every honest party output the sender's message."
	}
}

// Termination2 checks the course's observable Liveness Preservation criterion:
// P = all honest participants started and one output; Q = all honest parties output.
// A quiescent run with P and not Q is a witness. This deliberately does not
// detect infinite ping-pong executions in which honest work remains possible.
func Termination2(sid dissy.SID, parties []dissy.ID, sender dissy.ID) Check {
	parties = slices.Clone(parties)
	return func(view View) (bool, string) {
		state, valid := inspectBroadcast(view, sid, parties, sender)
		if !valid || !state.allConfigured {
			return false, "Start the broadcast at every honest party."
		}
		if len(state.outputs) == 0 {
			return false, "No honest party has output yet; the Termination 2 obligation has not arisen."
		}
		if len(state.outputs) == state.honest {
			return false, "Every honest party has output; nobody was left waiting."
		}
		if !view.Quiescent(sid) {
			return false, "An honest party is still waiting. Finish the remaining steps and deliveries at honest parties in this broadcast."
		}
		return true, "Good work! Liveness Preservation was violated: an honest party output, another is still waiting, and honest execution is stuck."
	}
}

// Termination1 checks Liveness Preservation for an honest sender's broadcast.
// It needs an actual input and an honest stall, not merely missing outputs.
func Termination1(sid dissy.SID, parties []dissy.ID, sender dissy.ID) Check {
	parties = slices.Clone(parties)
	return func(view View) (bool, string) {
		state, valid := inspectBroadcast(view, sid, parties, sender)
		if !valid || !state.allConfigured {
			return false, "Start the broadcast at every honest party."
		}
		endpoint := dissy.Endpoint{SID: sid, Party: sender}
		if _, given := portValue(view.History(endpoint), dissy.EventInput, endpoint, "msg"); view.Corrupted(sender) || !given {
			return false, "The honest sender must receive its broadcast input."
		}
		if len(state.outputs) == state.honest {
			return false, "Every honest party has output; nobody was left waiting."
		}
		if !view.Quiescent(sid) {
			return false, "Finish the remaining steps and deliveries at honest parties in this broadcast."
		}
		return true, "Good work! Liveness Preservation was violated: the honest sender has its input, but honest execution is stuck before everyone outputs."
	}
}

// Agreement is a safety check: two conflicting honest outputs suffice, even
// if other messages or actor steps remain. Only the selected session counts.
func Agreement(sid dissy.SID, parties []dissy.ID, sender dissy.ID) Check {
	parties = slices.Clone(parties)
	return func(view View) (bool, string) {
		state, valid := inspectBroadcast(view, sid, parties, sender)
		if !valid {
			return false, "Check the broadcast configuration at the honest parties."
		}
		var first dissy.ID
		for _, party := range parties {
			value, output := state.outputs[party]
			if !output {
				continue
			}
			if first == "" {
				first = party
				continue
			}
			if !bytes.Equal(value, state.outputs[first]) {
				return true, fmt.Sprintf("Good work! Agreement was violated: %s and %s output different messages.", first, party)
			}
		}
		return false, "Agreement has not been violated: no two honest outputs disagree."
	}
}

// broadcastState summarizes the honest callers' configuration and observed
// outputs for one broadcast session.
type broadcastState struct {
	honest        int
	allConfigured bool
	outputs       map[dissy.ID]dissy.Body
}

// inspectBroadcast reads caller-facing port events at the requested SID. This
// lets the property check use the same observations across broadcast
// implementations.
func inspectBroadcast(view View, sid dissy.SID, parties []dissy.ID, sender dissy.ID) (broadcastState, bool) {
	state := broadcastState{allConfigured: true, outputs: make(map[dissy.ID]dissy.Body)}
	if view.Failure() != "" {
		return state, false
	}
	for _, party := range parties {
		if view.Corrupted(party) {
			continue
		}
		endpoint := dissy.Endpoint{SID: sid, Party: party}
		state.honest++
		history := view.History(endpoint)
		configuration, available := portValue(history, dissy.EventInput, endpoint, "sender")
		if !available {
			state.allConfigured = false
		} else if named, ok := dissy.UnmarQ[dissy.ID](configuration); !ok || named != sender {
			return state, false
		}
		if value, output := portValue(history, dissy.EventOutput, endpoint, "msg"); output {
			state.outputs[party] = value
		}
	}
	return state, state.honest > 0
}

// Histories already contain normalized JSON. Inspect the opaque value without
// imposing the example application's string interpretation on the broadcast.
func portValue(history []dissy.Event, kind dissy.EventKind, endpoint dissy.Endpoint, mid dissy.ID) (dissy.Body, bool) {
	for _, event := range history {
		if event.Kind != kind || event.MID != mid || (kind == dissy.EventInput && event.To != endpoint) || (kind == dissy.EventOutput && event.From != endpoint) {
			continue
		}
		return event.Body, true
	}
	return nil, false
}
