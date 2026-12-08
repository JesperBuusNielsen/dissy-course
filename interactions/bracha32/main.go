// Command bracha32 opens the three-party broadcast variant with an ECHO
// threshold of two.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructBracha32Parties, explorers.Options{
		View: explorers.InitialView("bracha32"),
	})
}
