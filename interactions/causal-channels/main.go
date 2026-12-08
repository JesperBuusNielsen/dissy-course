// Command causal-channels opens causal delivery with explicit broadcast and
// peer-channel actors.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructCausalDeliveryParties)
}
