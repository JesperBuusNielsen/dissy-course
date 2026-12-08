// Command badbracha opens the four-party broadcast variant that omits the READY
// relay.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructBadBrachaParties, explorers.Options{
		View: explorers.InitialView("badbracha"),
	})
}
