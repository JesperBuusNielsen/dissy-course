package games

import (
	"fmt"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// SVUPSteps follows ordinary SVUP: arrange the M-votes and an admission delay,
// then finish the run and observe its four independent coin updates.
func SVUPSteps() Check {
	return func(view View) (bool, string) {
		state := observeSVUPSteps(view)
		switch {
		case state.unavailable != "":
			return false, state.unavailable
		case state.invalid != "":
			return false, state.invalid + " Start a fresh attempt."
		case !state.split:
			return false, fmt.Sprintf("Make exactly two parties broadcast M-vote 0 and two broadcast M-vote 1. So far: %d zeros and %d ones.", state.major[0], state.major[1])
		case !state.admittedLater:
			return false, "Deliver an M-vote before its supporting V-votes, run that recipient, then deliver the missing support and run it again."
		case !state.finished:
			return false, fmt.Sprintf("Finish all broadcasts and actor steps: %d of 32 broadcast deliveries and %d of 4 coin updates are complete.", state.broadcasts, state.updates[0]+state.updates[1])
		case !state.agree:
			return false, "All steps are complete, but the coins split 2–2 this time. That is an unlucky outcome, not a protocol error. Start a fresh attempt; recorded coins cannot be rerolled."
		default:
			return true, "You did it! Two M-votes had each bit, an early M-vote waited for its support, and at least three ordinary coin updates agree."
		}
	}
}

// SVUPStepsProgress reports the split in M-votes, admission of an initially
// unsupported vote, and the outcome of the four updates.
func SVUPStepsProgress(view View) []Milestone {
	state := observeSVUPSteps(view)
	valid := state.unavailable == "" && state.invalid == ""
	return []Milestone{
		{Label: "Broadcast two M-votes of each bit", Complete: valid && state.split},
		{Label: "An early M-vote waits for support, then is admitted", Complete: valid && state.admittedLater},
		{Label: "Finish with at least three equal coin updates", Complete: valid && state.finished && state.agree},
	}
}

// svupStepsObservation holds the evidence for the three voting milestones,
// including the distinction between an arrived M-vote and its admission.
type svupStepsObservation struct {
	unavailable   string
	invalid       string
	major         [2]int
	updates       [2]int
	broadcasts    int
	split         bool
	admittedLater bool
	finished      bool
	agree         bool
}

// observeSVUPSteps reconstructs vote support and updates from local histories
// so the checker can recognize progress at later observation boundaries.
func observeSVUPSteps(view View) svupStepsObservation {
	state := svupStepsObservation{}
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
		if !slices.Contains(endpoints, dissy.Endpoint{SID: svupActivitySID, Party: party}) {
			state.unavailable = "Start all four parties, then choose the broadcast deliveries."
			return state
		}
	}
	for index, party := range parties {
		endpoint := dissy.Endpoint{SID: svupActivitySID, Party: party}
		parent := dissy.Endpoint{SID: "/base", Party: party}
		ownMajor := dissy.Endpoint{SID: svupActivitySID.Child("major" + party), Party: party}
		inputs, majorSent, coins, updates := 0, 0, 0, 0
		var coin util.Bit
		coinInActivation := false
		votes := map[dissy.ID]util.Bit{}
		majors := map[dissy.ID]util.Bit{}
		waiting := map[dissy.ID]bool{}
		for _, event := range view.History(endpoint) {
			switch {
			case event.Kind == dissy.EventActivate:
				coinInActivation = false
				if inputs == 0 {
					continue // SVUP returns immediately before its initial vote.
				}
				// Admission has no separate Event. At each actual activation,
				// apply exactly SVUP4.admittedMajor's predicate to the available
				// child outputs. Merely arriving before support is insufficient.
				var countV [2]int
				for _, bit := range votes {
					countV[bit]++
				}
				for sender, bit := range majors {
					supported := countV[bit] >= 2 && countV[1-bit] >= 1
					if supported && waiting[sender] {
						state.admittedLater = true
					}
					if !supported {
						waiting[sender] = true
					}
				}
			case event.Kind == dissy.EventInput && event.To == endpoint && event.MID == "vote":
				bit, ok := dissy.UnmarQ[util.Bit](event.Body)
				inputs++
				if event.From != parent || !ok || bit != util.Bit(index/2) || inputs != 1 {
					state.invalid = "The initial V-votes must be 0, 0, 1, 1."
					return state
				}
			case event.Kind == dissy.EventInput && event.From == endpoint && event.To == ownMajor && event.MID == "msg":
				bit, ok := dissy.UnmarQ[util.Bit](event.Body)
				majorSent++
				if !ok || majorSent != 1 {
					state.invalid = "Each party must broadcast exactly one M-vote."
					return state
				}
				state.major[bit]++
				if state.major[bit] > 2 {
					state.invalid = "More than two parties have broadcast the same M-vote."
					return state
				}
			case event.Kind == dissy.EventChoice && event.From == endpoint:
				bit, ok := dissy.UnmarQ[util.Bit](event.Body)
				coins++
				if event.To != endpoint || event.CID != "coin" || !ok || coins != 1 {
					state.invalid = "Each party must use its one recorded coin."
					return state
				}
				coin, coinInActivation = bit, true
			case event.Kind == dissy.EventOutput && event.From == endpoint:
				if event.MID == "decide" {
					state.invalid = "This activity requires coin updates, without a decision."
					return state
				}
				if event.MID != "update" {
					continue
				}
				bit, ok := dissy.UnmarQ[util.Bit](event.Body)
				updates++
				if event.To != parent || !ok || updates != 1 || !coinInActivation || bit != coin {
					state.invalid = "Each update must use the coin sampled in that activation."
					return state
				}
				state.updates[bit]++
			case event.Kind == dissy.EventOutput && event.To == endpoint && event.MID == "msg":
				// Count each of the eight broadcasts once at this recipient.
				for _, sender := range parties {
					for _, stage := range []dissy.ID{"vote", "major"} {
						child := dissy.Endpoint{SID: svupActivitySID.Child(stage + sender), Party: party}
						if event.From != child {
							continue
						}
						arrivals := votes
						if stage == "major" {
							arrivals = majors
						}
						bit, ok := dissy.UnmarQ[util.Bit](event.Body)
						_, duplicate := arrivals[sender]
						if !ok || duplicate {
							state.invalid = "A broadcast must output exactly one bit at its recipient."
							return state
						}
						arrivals[sender] = bit
						state.broadcasts++
					}
				}
			}
		}
		if inputs == 0 {
			state.unavailable = "Give all four parties their initial V-votes: 0, 0, 1, 1."
			return state
		}
	}
	state.split = state.major == [2]int{2, 2}
	state.finished = state.broadcasts == 32 && state.updates[0]+state.updates[1] == 4 && view.Quiescent(svupActivitySID)
	state.agree = state.updates[0] >= 3 || state.updates[1] >= 3
	return state
}
