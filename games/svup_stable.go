package games

import (
	"fmt"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// SVUPStable checks the update-before-decision lesson of Fig. 12.3.
// Only the two milestones matter; independent deliveries may be interleaved.
func SVUPStable() Check {
	return func(view View) (bool, string) {
		state := observeSVUPStable(view)
		switch {
		case state.problem != "":
			return false, state.problem
		case !state.updated:
			return false, "Make P1 output U0 before D0. Delay its third V0 while supplying enough admitted M0 votes for a deterministic update."
		case !state.finished:
			return false, fmt.Sprintf("The update milestone is complete. Continue until all four parties decide 0 and finish their local steps: %d of 4 have decided.", state.decisions)
		default:
			return true, "You did it! P1 updated to 0, later decided 0, and all four parties finished. UPDATE must leave DECIDE enabled."
		}
	}
}

// SVUPStableProgress reports P1's update before its decision and the eventual
// completion of all four decisions.
func SVUPStableProgress(view View) []Milestone {
	state := observeSVUPStable(view)
	valid := state.problem == ""
	return []Milestone{
		{Label: "P1 outputs U0 before D0", Complete: valid && state.updated},
		{Label: "All four parties decide 0 and finish their local steps", Complete: valid && state.finished},
	}
}

// svupStableObservation collects the witnesses needed to recognize the order of
// upper outputs in Figure 12.3.
type svupStableObservation struct {
	problem           string
	updated, finished bool
	decisions         int
}

// observeSVUPStable reconstructs the update and decision order at P1, then
// checks the other parties' decisions and local idleness.
func observeSVUPStable(view View) svupStableObservation {
	state := svupStableObservation{}
	if view.Failure() != "" {
		state.problem = "The execution failed. Start a fresh run."
		return state
	}
	initial := [4]util.Bit{0, 0, 1, 0}
	terminated := 0
	for i, party := range []dissy.ID{"P1", "P2", "P3", "P4"} {
		endpoint := dissy.Endpoint{SID: svupActivitySID, Party: party}
		parent := dissy.Endpoint{SID: "/base", Party: party}
		if view.Corrupted(party) {
			state.problem = "Keep all four parties honest."
			return state
		}
		if !slices.Contains(view.Endpoints(), endpoint) {
			state.problem = "Start all four parties with inputs 0, 0, 1, 0."
			return state
		}
		inputs, updates, decisions := 0, 0, 0
		stopped := false
		for _, event := range view.History(endpoint) {
			switch {
			case event.Kind == dissy.EventInput && event.To == endpoint && event.MID == "vote":
				bit, ok := dissy.UnmarQ[util.Bit](event.Body)
				inputs++
				if event.From != parent || !ok || bit != initial[i] || inputs != 1 {
					state.problem = "This figure starts with inputs 0, 0, 1, 0. Start a fresh run."
					return state
				}
			case event.Kind == dissy.EventChoice && event.From == endpoint:
				state.problem = "The stable triple should need no coin: only M0 can be justified. Start a fresh run."
				return state
			case event.Kind == dissy.EventOutput && event.From == endpoint &&
				(event.MID == "update" || event.MID == "decide"):
				bit, ok := dissy.UnmarQ[util.Bit](event.Body)
				if event.To != parent || !ok || bit != 0 || stopped {
					state.problem = "This stable run should only update or decide 0 before termination. Start a fresh run."
					return state
				}
				if event.MID == "update" {
					updates++
					if updates != 1 || decisions != 0 {
						state.problem = "An update must precede the decision. Start a fresh run."
						return state
					}
					if party == "P1" {
						state.updated = true
					}
				} else {
					decisions++
					if decisions != 1 || party == "P1" && !state.updated {
						state.problem = "P1 decided before updating. Start a fresh run and delay its third V0 until after U0."
						return state
					}
				}
			case event.Kind == dissy.EventTerminate && event.From == endpoint:
				stopped = true
			}
		}
		if inputs != 1 {
			state.problem = "Start all four parties with inputs 0, 0, 1, 0."
			return state
		}
		state.decisions += decisions
		if stopped && decisions == 1 {
			terminated++
		}
	}
	// Unused broadcast copies may remain, just as in the figure. Termination
	// and actor idleness establish completion without demanding those copies.
	idle, ok := view.(IdleView)
	state.finished = state.updated && terminated == 4 && ok && idle.ActorsIdle(svupActivitySID)
	return state
}
