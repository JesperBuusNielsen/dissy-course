// Command causal-queue-deadlock opens the exercise in which checking only the
// head can stall a causal delivery queue.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructCausalHeadOnlyParties, explorers.Options{
		View: explorers.InitialView("causal-queue-deadlock"),
		Game: explorers.LocalPractice("A blocked pending queue", games.CausalQueueDeadlock()),
	})
}
