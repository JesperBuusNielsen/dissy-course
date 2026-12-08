package games

import (
	"fmt"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

const svupActivitySID dissy.SID = "/base/agreement"

// SVUPBrokenCoins distinguishes the source of each update, not just its bit:
// P1/P2 must sample 0, while P3/P4 must update to 1 without sampling a coin.
func SVUPBrokenCoins() Check {
	return func(view View) (bool, string) {
		state := observeSVUPBrokenCoins(view)
		switch {
		case state.unavailable != "":
			return false, state.unavailable
		case state.invalid != "":
			return false, state.invalid + " Reset and try again."
		case state.coinUpdates != 2:
			return false, "Make P1 and P2 each output update 0 by sampling coin 0."
		case state.deterministicUpdates != 2:
			return false, "Make P3 and P4 each output update 1 without sampling a coin."
		case !state.completed:
			return false, fmt.Sprintf("The four updates have the required sources. Finish all broadcasts and actor steps: %d of 32 broadcast deliveries are complete.", state.broadcasts)
		default:
			return true, "You did it! P1 and P2 sampled coin 0, P3 and P4 updated to 1 without a coin, and all broadcasts and actor steps completed."
		}
	}
}

// SVUPBrokenCoinsProgress shows the two kinds of update and the completion of
// their broadcasts as separate milestones.
func SVUPBrokenCoinsProgress(view View) []Milestone {
	state := observeSVUPBrokenCoins(view)
	valid := state.unavailable == "" && state.invalid == ""
	return []Milestone{
		{Label: "P1 and P2 update to 0 using their coins", Complete: valid && state.coinUpdates == 2},
		{Label: "P3 and P4 update to 1 without coins", Complete: valid && state.deterministicUpdates == 2},
		{Label: "All broadcasts and actor steps completed", Complete: valid && state.completed},
	}
}

// svupBrokenCoinsObservation distinguishes updates backed by a recorded local
// coin from updates produced without a coin.
type svupBrokenCoinsObservation struct {
	unavailable          string
	invalid              string
	coinUpdates          int
	deterministicUpdates int
	broadcasts           int
	completed            bool
}

// observeSVUPBrokenCoins reads each party's local choices, broadcast deliveries
// and upper outputs to reconstruct the fixed-coin run.
func observeSVUPBrokenCoins(view View) svupBrokenCoinsObservation {
	state := svupBrokenCoinsObservation{}
	if view.Failure() != "" {
		state.unavailable = "The execution failed. Start a fresh attempt."
		return state
	}
	parties := []dissy.ID{"P1", "P2", "P3", "P4"}
	endpoints := view.Endpoints()
	for _, party := range parties {
		if view.Corrupted(party) {
			state.unavailable = "Keep all four parties honest."
			return state
		}
		endpoint := dissy.Endpoint{SID: svupActivitySID, Party: party}
		if !slices.Contains(endpoints, endpoint) {
			state.unavailable = "Start all four parties, then choose the broadcast deliveries."
			return state
		}
	}
	for index, party := range parties {
		endpoint := dissy.Endpoint{SID: svupActivitySID, Party: party}
		parent := dissy.Endpoint{SID: "/base", Party: party}
		want := util.Bit(index / 2)
		usesCoin := index < 2
		inputs, updates, coins := 0, 0, 0
		coinInActivation := false
		for _, event := range view.History(endpoint) {
			if event.Kind == dissy.EventActivate {
				coinInActivation = false
			}
			if event.Kind == dissy.EventInput && event.To == endpoint && event.MID == "vote" {
				vote, ok := dissy.UnmarQ[util.Bit](event.Body)
				inputs++
				if event.From != parent || !ok || vote != want || inputs != 1 {
					state.invalid = "The initial V-votes must be 0, 0, 1, 1."
					return state
				}
			}
			if event.Kind == dissy.EventChoice && event.From == endpoint {
				bit, ok := dissy.UnmarQ[util.Bit](event.Body)
				coins++
				if !usesCoin || event.To != endpoint || event.CID != "coin" || !ok || bit != 0 || coins != 1 {
					state.invalid = fmt.Sprintf("%s has already made a choice inconsistent with the required update.", party)
					return state
				}
				coinInActivation = true
			}
			if event.Kind != dissy.EventOutput || event.From != endpoint {
				continue
			}
			if event.MID == "decide" {
				state.invalid = "This activity requires updates without any decision."
				return state
			}
			if event.MID != "update" {
				continue
			}
			bit, ok := dissy.UnmarQ[util.Bit](event.Body)
			updates++
			if !ok || bit != want || updates != 1 || event.To != parent || usesCoin != coinInActivation {
				state.invalid = fmt.Sprintf("%s has already produced an update with the wrong bit or source.", party)
				return state
			}
		}
		if inputs == 0 {
			state.unavailable = "Give all four parties their initial V-votes: 0, 0, 1, 1."
			return state
		}
		if updates == 1 {
			if usesCoin {
				state.coinUpdates++
			} else {
				state.deterministicUpdates++
			}
		}
		// Quiescence alone does not prove that a missing broadcast was started.
		// Require all eight ARBs to have output at each of the four recipients.
		for _, stage := range []dissy.ID{"vote", "major"} {
			for _, sender := range parties {
				child := dissy.Endpoint{SID: svupActivitySID.Child(stage + sender), Party: party}
				outputs := 0
				for _, event := range view.History(child) {
					if event.Kind != dissy.EventOutput || event.From != child || event.To != endpoint || event.MID != "msg" {
						continue
					}
					_, ok := dissy.UnmarQ[util.Bit](event.Body)
					outputs++
					if !ok || outputs != 1 {
						state.invalid = "A broadcast did not output exactly one bit at its recipient."
						return state
					}
				}
				state.broadcasts += outputs
			}
		}
	}
	state.completed = state.coinUpdates == 2 && state.deterministicUpdates == 2 && state.broadcasts == 32 && view.Quiescent(svupActivitySID)
	return state
}
