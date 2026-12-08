// Package explorers assembles the examples offered by the browser launchers.
// Names select ordinary Go constructors, never protocol types loaded from data.
package explorers

import (
	"fmt"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/webui"
)

// Construct builds fresh Parties with their libraries and base actors. The launcher can
// call it again on reset and attach a new transport and scheduler to the result.
type Construct func() []*dissy.Party

// InitialView belongs to the launcher, not to the example or protocol.
func InitialView(id string) *webui.ViewDefaults {
	switch id {
	case "svup-emulated", "aba-emulated", "svup-broken-coins", "svup-figure", "svup-stable":
		return &webui.ViewDefaults{AutoStep: true, GlobalTime: true, FoldEmulators: true}
	case "svup", "aba":
		return &webui.ViewDefaults{AutoStep: true, GlobalTime: true}
	case "causal-present":
		return &webui.ViewDefaults{
			ShowBase:     true,
			ColouredMIDs: []string{"m1", "m2", "m3", "m4", "m5", "m6", "m7", "m8", "m9", "m10", "m11", "m12", "m13", "m14", "m15", "m16", "m17", "m18"},
		}
	case "reply-before-question":
		return &webui.ViewDefaults{ShowBase: true, GlobalTime: true}
	case "notfifo2143":
		return &webui.ViewDefaults{ShowBase: true, Verbose: true}
	case "causal-question-reply", "causal-target-clock", "causal-queue-deadlock", "causal-forgotten-sends", "causal-hidden-dependency":
		return &webui.ViewDefaults{ShowBase: true, AutoStep: true, GlobalTime: true, FoldEmulators: true}
	case "bracha", "badbracha", "bracha-puzzle", "bracha32", "bracha33",
		"bracha4-complete", "badbracha4-liveness", "bracha32-agreement", "bracha33-liveness":
		return &webui.ViewDefaults{
			AutoStep: true, GlobalTime: true,
			ColouredMIDs: []string{"msg", "echo", "ready"},
		}
	default:
		return nil
	}
}

// Demo resolves a launcher name to the constructor for that protocol example. Calling
// the constructor creates the execution.
func Demo(id string) (Construct, error) {
	switch id {
	case "causal-present":
		return examples.ConstructCausalPresentParties, nil
	case "multisession":
		return examples.ConstructMultisessionParties, nil
	case "fifo", "fifo-transactions":
		return examples.ConstructFIFOParties, nil
	case "notfifo":
		return examples.ConstructNotFIFOParties, nil
	case "fifo-messages":
		return examples.ConstructFIFOMessageParties, nil
	case "notfifo-messages":
		return examples.ConstructNotFIFOMessageParties, nil
	case "bracha":
		return examples.ConstructBrachaParties, nil
	case "badbracha":
		return examples.ConstructBadBrachaParties, nil
	case "bracha-puzzle":
		return examples.ConstructBrachaPuzzleParties, nil
	case "bracha32":
		return examples.ConstructBracha32Parties, nil
	case "bracha33":
		return examples.ConstructBracha33Parties, nil
	case "arb":
		return examples.ConstructARBParties, nil
	case "arb-corrupt":
		return examples.ConstructCorruptARBParties, nil
	case "svup-emulated":
		return examples.ConstructEmulatedSVUPParties, nil
	case "aba-emulated":
		return examples.ConstructEmulatedABAParties, nil
	case "svup":
		return examples.ConstructSVUPParties, nil
	case "aba":
		return examples.ConstructABAParties, nil
	case "causal":
		return examples.ConstructEmulatedCausalParties, nil
	case "causal-question-reply":
		return examples.ConstructCausalQuestionReplyParties, nil
	case "causal-channels":
		return examples.ConstructCausalDeliveryParties, nil
	default:
		return nil, fmt.Errorf("unknown demo %q", id)
	}
}

// Game pairs a catalogue activity with its Party constructor and the checks that
// observe the run. The same protocol can be used in several exercises with different
// goals.
func Game(activity games.Activity) (Construct, games.Game, error) {
	parties := []dissy.ID{"P1", "P2", "P3", "P4"}
	three := []dissy.ID{"P1", "P2", "P3"}
	switch activity.ID {
	case "svup-stable":
		return examples.ConstructStableSVUPParties,
			activity.WithProgress(games.SVUPStable(), games.SVUPStableProgress), nil
	case "svup-figure":
		return examples.ConstructFigureSVUPParties,
			activity.WithProgress(games.SVUPFigure(), games.SVUPFigureProgress), nil
	case "svup-emulated":
		return examples.ConstructEmulatedSVUPParties,
			activity.WithProgress(games.SVUPSteps(), games.SVUPStepsProgress), nil
	case "svup-broken-coins":
		return examples.ConstructBrokenCoinSVUPParties,
			activity.WithProgress(games.SVUPBrokenCoins(), games.SVUPBrokenCoinsProgress), nil
	case "causal-question-reply":
		return examples.ConstructCausalQuestionReplyParties,
			activity.WithProgress(games.CausalQuestionReply(), games.CausalQuestionReplyProgress), nil
	case "causal-target-clock":
		return examples.ConstructCausalTargetClockParties,
			activity.WithProgress(games.CausalTargetClock(), games.CausalTargetClockProgress), nil
	case "causal-queue-deadlock":
		return examples.ConstructCausalHeadOnlyParties, activity.WithCheck(games.CausalQueueDeadlock()), nil
	case "causal-forgotten-sends":
		return examples.ConstructCausalForgottenSendsParties, activity.WithCheck(games.CausalForgottenSendDeadlock()), nil
	case "causal-hidden-dependency":
		return examples.ConstructCausalEarlyMergeParties, activity.WithCheck(games.CausalHiddenDependency()), nil
	case "reply-before-question":
		return examples.ConstructQuestionReplyParties, activity.WithCheck(games.ReplyBeforeQuestion()), nil
	case "notfifo2143":
		return examples.ConstructNotFIFO2143Parties, activity.WithCheck(games.NotFIFO2143()), nil
	case "bracha4-complete":
		return examples.ConstructBrachaParties, activity.WithCheck(games.BroadcastCompletion("/base/bracha1", parties, "P1")), nil
	case "badbracha4-liveness":
		return examples.ConstructBadBrachaParties, activity.WithCheck(games.Termination2("/base/bracha1", parties, "P1")), nil
	case "bracha32-agreement":
		return examples.ConstructBracha32Parties, activity.WithCheck(games.Agreement("/base/bracha1", three, "P1")), nil
	case "bracha33-liveness":
		return examples.ConstructBracha33Parties, activity.WithCheck(games.Termination1("/base/bracha1", three, "P1")), nil
	default:
		return nil, nil, fmt.Errorf("unknown game ID %q", activity.ID)
	}
}

// New creates a browser explorer that runs the supplied Parties over a shared in-memory
// transport. Each reset builds a fresh execution and reinstalls the exercise setup.
func New(construct Construct, game games.Game, setup ...webui.ExecutionSetup) (*webui.Server, error) {
	server, err := webui.NewRecovery(func() ([]*dissy.Party, *dissy.Scheduler, error) {
		parties := construct()
		transport := dissy.NewInMemoryTransport()
		scheduler := dissy.NewScheduler()
		for _, party := range parties {
			party.SetTransport(transport)
			scheduler.Attach(party)
		}
		return parties, scheduler, nil
	}, setup...)
	if err != nil {
		return nil, err
	}
	server.SetGame(game)
	registerBodyPrinters(server)
	return server, nil
}
