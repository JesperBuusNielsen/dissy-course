// Command bracha32-agreement pairs the low ECHO threshold with a check for
// conflicting honest outputs.
package main

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructBracha32Parties, explorers.Options{
		View: explorers.InitialView("bracha32-agreement"),
		Game: explorers.LocalPractice("Break Agreement", games.Agreement("/base/bracha1", []dissy.ID{"P1", "P2", "P3"}, "P1")),
	})
}
