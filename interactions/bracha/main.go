// Command bracha opens an honest four-party Bracha broadcast.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructBrachaParties, explorers.Options{
		View: explorers.InitialView("bracha"),
	})
}
