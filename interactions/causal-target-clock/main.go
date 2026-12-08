// Command causal-target-clock opens the exercise on producing a particular
// vector stamp and observing its effect at the receiver.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructCausalTargetClockParties, explorers.Options{
		View: explorers.InitialView("causal-target-clock"),
		Game: explorers.LocalPractice("Build the clock (2, 0, 1)", games.CausalTargetClock(), games.CausalTargetClockProgress),
	})
}
