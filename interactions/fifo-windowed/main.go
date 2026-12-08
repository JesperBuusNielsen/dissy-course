// Command fifo-windowed opens the hundred-message example with a windowed FIFO
// receiver.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructWindowedFIFOParties)
}
