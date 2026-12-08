// Command bracha4-complete asks the student to complete a four-party broadcast
// through all four caller outputs.
package main

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructBrachaParties, explorers.Options{
		View: explorers.InitialView("bracha4-complete"),
		Game: explorers.LocalPractice("Run Bracha4 to completion", games.BroadcastCompletion("/base/bracha1", []dissy.ID{"P1", "P2", "P3", "P4"}, "P1")),
	})
}
