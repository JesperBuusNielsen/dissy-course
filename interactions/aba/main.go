// Command aba opens the four-party agreement with real SVUP phases and Bracha
// broadcasts.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructABAParties)
}
