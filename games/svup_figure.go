package games

import (
	"fmt"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// SVUPFigure checks the local delivery order in Fig. 12.2. Independent actions
// at different parties can be interleaved freely; screen positions do not count.
func SVUPFigure() Check {
	return func(view View) (bool, string) {
		state := observeSVUPFigure(view)
		switch {
		case state.problem != "":
			return false, state.problem
		case !state.prefix:
			return false, "Follow Fig. 12.2 to deliver P2's M0 to P3 after P3's own M1, including the deliveries in its causal past."
		case !state.waited:
			return false, "Deliver P4's M1 to P3, then let P3 become unstepable. Notice that U has not activated: P2's M0 is still waiting for its supporting V0 from P4."
		case !state.finished:
			return false, fmt.Sprintf("Continue the run until all four coins have flipped and no actor can step. %d of 4 coin updates are complete; any coin results count.", state.coins)
		default:
			return true, "You did it! P3 waited for the missing justification, then all four parties flipped their coins and became unstepable. The coins need not agree."
		}
	}
}

// SVUPFigureProgress displays the milestones corresponding to P3's local
// prefix, its wait and the four local coins in Figure 12.2.
func SVUPFigureProgress(view View) []Milestone {
	state := observeSVUPFigure(view)
	valid := state.problem == ""
	return []Milestone{
		{Label: "P3 receives P2's M0 after its own M1, with the figure's causal past", Complete: valid && state.prefix},
		{Label: "After P4's M1, P3 is unstepable and U has not activated", Complete: valid && state.waited},
		{Label: "All four coins flipped and the SVUP actors and their children unstepable", Complete: valid && state.finished},
	}
}

// svupFigureObservation stores the local causal witnesses and final coin count
// needed to recognize the figure.
type svupFigureObservation struct {
	problem                  string
	prefix, waited, finished bool
	coins                    int
}

// observeSVUPFigure reconstructs the relevant delivery order at each party from
// the observed run.
func observeSVUPFigure(view View) svupFigureObservation {
	state := svupFigureObservation{}
	if view.Failure() != "" {
		state.problem = "The execution failed. Start a fresh run."
		return state
	}
	parties := []dissy.ID{"P1", "P2", "P3", "P4"}
	initial := [4]util.Bit{0, 1, 1, 0}
	major := [4]util.Bit{0, 0, 1, 1}
	triples := [4][]dissy.ID{
		{"voteP1", "voteP2", "voteP4"},
		{"voteP1", "voteP2", "voteP4"},
		{"voteP1", "voteP2", "voteP3"},
		{"voteP2", "voteP3", "voteP4"},
	}
	p3Prefix := []dissy.ID{"voteP1", "voteP2", "voteP3", "majorP3", "majorP2", "majorP4"}
	published := [4]bool{}
	for i, party := range parties {
		endpoint := dissy.Endpoint{SID: svupActivitySID, Party: party}
		parent := dissy.Endpoint{SID: "/base", Party: party}
		if view.Corrupted(party) {
			state.problem = "Keep all four parties honest."
			return state
		}
		if !slices.Contains(view.Endpoints(), endpoint) {
			state.problem = "Start all four parties with inputs 0, 1, 1, 0."
			return state
		}
		var arrivals []dissy.ID
		inputs, coins, updates := 0, 0, 0
		var coin util.Bit
		coinInActivation := false
		history := view.History(endpoint)
		for index, event := range history {
			switch {
			case event.Kind == dissy.EventActivate:
				coinInActivation = false
				// An actual, effect-free activation establishes the waiting
				// state. Keep this historical witness after the later coin.
				if party == "P3" && inputs == 1 && len(arrivals) == 6 && coins == 0 && updates == 0 &&
					slices.Equal(arrivals, p3Prefix) && causalSilentActivation(history, index, endpoint) {
					state.waited = true
				}
			case event.Kind == dissy.EventInput && event.To == endpoint && event.MID == "vote":
				bit, ok := dissy.UnmarQ[util.Bit](event.Body)
				inputs++
				if event.From != parent || !ok || bit != initial[i] || inputs != 1 {
					state.problem = "This figure starts with inputs 0, 1, 1, 0. Start a fresh run."
					return state
				}
			case event.Kind == dissy.EventInput && event.From == endpoint &&
				event.To == (dissy.Endpoint{SID: svupActivitySID.Child("major" + party), Party: party}) && event.MID == "msg":
				bit, ok := dissy.UnmarQ[util.Bit](event.Body)
				if !ok || bit != major[i] || published[i] || !slices.Equal(arrivals, triples[i]) {
					state.problem = fmt.Sprintf("%s did not form its M-vote from the V-vote triple in the figure's order. Start a fresh run.", party)
					return state
				}
				published[i] = true
			case event.Kind == dissy.EventOutput && event.To == endpoint && event.MID == "msg":
				for senderIndex, sender := range parties {
					for _, stage := range []dissy.ID{"vote", "major"} {
						child := stage + sender
						if event.From != (dissy.Endpoint{SID: svupActivitySID.Child(child), Party: party}) {
							continue
						}
						want := initial[senderIndex]
						if stage == "major" {
							want = major[senderIndex]
						}
						bit, ok := dissy.UnmarQ[util.Bit](event.Body)
						if !ok || bit != want || slices.Contains(arrivals, child) {
							state.problem = "The received votes differ from the figure. Start a fresh run."
							return state
						}
						arrivals = append(arrivals, child)
						if party != "P3" {
							continue
						}
						if len(arrivals) <= len(p3Prefix) && !slices.Equal(arrivals, p3Prefix[:len(arrivals)]) ||
							len(arrivals) > len(p3Prefix) && !state.waited {
							state.problem = "P3's delivery order skipped a figure milestone. Start a fresh run; leave P4's V0 pending until P3 has become unstepable after P4's M1."
							return state
						}
						if len(arrivals) == 5 {
							state.prefix = true
						}
					}
				}
			case event.Kind == dissy.EventChoice && event.From == endpoint:
				bit, ok := dissy.UnmarQ[util.Bit](event.Body)
				coins++
				if !ok || coins != 1 || event.To != endpoint || event.CID != "coin" {
					state.problem = "Each party must use its one recorded coin. Start a fresh run."
					return state
				}
				coin, coinInActivation = bit, true
			case event.Kind == dissy.EventOutput && event.From == endpoint:
				if event.MID == "decide" {
					state.problem = "This split execution should update, not decide. Start a fresh run."
					return state
				}
				if event.MID == "update" {
					bit, ok := dissy.UnmarQ[util.Bit](event.Body)
					updates++
					if !ok || updates != 1 || event.To != parent || !coinInActivation || bit != coin {
						state.problem = "Every party must update using its own coin. Start a fresh run."
						return state
					}
				}
			}
		}
		if inputs != 1 {
			state.problem = "Start all four parties with inputs 0, 1, 1, 0."
			return state
		}
		if coins == 1 && updates == 1 {
			state.coins++
		}
	}
	state.prefix = state.prefix && published[1] && published[2]
	state.waited = state.prefix && state.waited && published[3]
	idle, ok := view.(IdleView)
	state.finished = state.waited && state.coins == 4 && ok && idle.ActorsIdle(svupActivitySID)
	return state
}
