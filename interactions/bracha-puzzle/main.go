// Command bracha-puzzle opens the broadcast puzzle with P3 under manual
// control.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructBrachaPuzzleParties, explorers.Options{
		View: explorers.InitialView("bracha-puzzle"),
	})
}
