// Command causal-hidden-dependency opens the unnecessary-blocking exercise with
// a clock updated on raw arrivals.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructCausalEarlyMergeParties, explorers.Options{
		View: explorers.InitialView("causal-hidden-dependency"),
		Game: explorers.LocalPractice("An invented dependency", games.CausalHiddenDependency()),
	})
}
