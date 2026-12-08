// Command bracha33 opens the three-party broadcast variant with an ECHO
// threshold of three.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructBracha33Parties, explorers.Options{
		View: explorers.InitialView("bracha33"),
	})
}
