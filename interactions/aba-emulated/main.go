// Command aba-emulated opens four-party agreement with schedulable ARB
// deliveries inside its SVUP phases.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructEmulatedABAParties)
}
