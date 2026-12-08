// Command causal opens causal delivery with a joint emulator supplying the
// broadcast service.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructEmulatedCausalParties)
}
