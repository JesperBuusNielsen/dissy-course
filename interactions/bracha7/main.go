// Command bracha7 opens a seven-party broadcast using the exercise’s Bracha7
// implementation.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructBracha7Parties, explorers.Options{
		View: explorers.InitialView("bracha"),
	})
}
