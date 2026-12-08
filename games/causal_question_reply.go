package games

import (
	"fmt"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/causal"
)

const causalQuestion = "Why did the chicken cross the road?"
const causalReply = "To get to the other side."

// CausalQuestionReply distinguishes the lower service's arrival order from
// CausalDelivery's output order, then asks the student to finish the run.
func CausalQuestionReply() Check {
	return func(view View) (bool, string) {
		state := observeCausalQuestionReply(view)
		switch {
		case state.unavailable != "":
			return false, state.unavailable
		case state.invalidOutputs:
			return false, "The upper outputs differ from one question followed by one reply at every party. Reset and try again."
		case !state.earlyReply && state.questionArrived:
			return false, "The question already arrived at C first. Reset and let B's reply arrive at C before A's question."
		case !state.earlyReply:
			return false, "Make B's reply arrive at C before A's question."
		case !state.completed:
			return false, fmt.Sprintf("The reply arrived first at C. Finish all deliveries and actor steps: %d of 6 upper outputs are complete.", state.outputs)
		default:
			return true, "You did it! The reply arrived first at C, but every party output the question before the reply. The execution is complete."
		}
	}
}

// CausalQuestionReplyProgress shows separately when C observed the early lower
// arrival and when the whole activity completed.
func CausalQuestionReplyProgress(view View) []Milestone {
	state := observeCausalQuestionReply(view)
	valid := state.unavailable == "" && !state.invalidOutputs
	return []Milestone{
		{Label: "Reply arrived before question at C", Complete: valid && state.earlyReply},
		{Label: "Execution completed", Complete: valid && state.completed},
	}
}

// causalQuestionReplyObservation summarizes the lower arrival order at C and
// the correctness and completeness of the upper outputs.
type causalQuestionReplyObservation struct {
	unavailable     string
	earlyReply      bool
	questionArrived bool
	invalidOutputs  bool
	outputs         int
	completed       bool
}

// observeCausalQuestionReply reconstructs these two levels from the endpoint
// histories, allowing a browser refresh to recover the same milestones.
func observeCausalQuestionReply(view View) causalQuestionReplyObservation {
	state := causalQuestionReplyObservation{}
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
		endpoint := dissy.Endpoint{SID: causalActivitySID, Party: party}
		if !slices.Contains(endpoints, endpoint) {
			state.unavailable = "Start all three parties, then choose the message deliveries."
			return state
		}
		history := view.History(endpoint)
		count := 0
		for _, event := range history {
			if party == "C" && event.Kind == dissy.EventOutput &&
				event.From == (dissy.Endpoint{SID: causalActivitySID.Child("broadcast"), Party: party}) &&
				event.To == endpoint && event.MID == "arrivals" {
				arrival, ok := dissy.UnmarQ[broadcast.Arrival[causal.StampedMessage]](event.Body)
				body, valid := dissy.UnmarQ[string](arrival.Body.Body)
				if ok && valid {
					if arrival.Sender == "B" && body == causalReply && !state.questionArrived {
						state.earlyReply = true
					}
					if arrival.Sender == "A" && body == causalQuestion {
						state.questionArrived = true
					}
				}
			}
			if event.Kind != dissy.EventOutput || event.From != endpoint || event.MID != "arrivals" {
				continue
			}
			arrival, ok := causalUpperOutput(event, endpoint)
			question := count == 0 && arrival.Sender == "A" && arrival.Body == causalQuestion
			reply := count == 1 && arrival.Sender == "B" && arrival.Body == causalReply
			if !ok || (!question && !reply) {
				state.invalidOutputs = true
			}
			count++
			state.outputs++
		}
	}
	state.completed = !state.invalidOutputs && state.outputs == 6 && view.Quiescent(causalActivitySID)
	return state
}
