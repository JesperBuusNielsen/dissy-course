// Command notfifo-transactions opens the transaction example with the unordered
// receiver bound in place of FIFO.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructNotFIFOParties)
}
