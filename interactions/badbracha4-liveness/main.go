// Command badbracha4-liveness pairs the missing READY relay with the broadcast
// liveness exercise.
package main

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructBadBrachaParties, explorers.Options{
		View: explorers.InitialView("badbracha4-liveness"),
		Game: explorers.LocalPractice("Break Liveness Preservation", games.Termination2("/base/bracha1", []dissy.ID{"P1", "P2", "P3", "P4"}, "P1")),
	})
}
