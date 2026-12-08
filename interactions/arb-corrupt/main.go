// Command arb-corrupt opens ARB with a corrupt sender so the scheduler can
// choose the first honest delivery.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructCorruptARBParties)
}
