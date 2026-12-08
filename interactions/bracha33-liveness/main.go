// Command bracha33-liveness pairs the higher ECHO threshold with the
// honest-sender liveness check.
package main

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructBracha33Parties, explorers.Options{
		View: explorers.InitialView("bracha33-liveness"),
		Game: explorers.LocalPractice("A higher ECHO threshold", games.Termination1("/base/bracha1", []dissy.ID{"P1", "P2", "P3"}, "P1")),
	})
}
