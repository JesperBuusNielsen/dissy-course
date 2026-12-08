// Command notfifo2143 opens the four-message output-order exercise with a local
// practice check.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructNotFIFO2143Parties, explorers.Options{
		View: explorers.InitialView("notfifo2143"),
		Game: explorers.LocalPractice("Output m2, m1, m4, m3", games.NotFIFO2143()),
	})
}
