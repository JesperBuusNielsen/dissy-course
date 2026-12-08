// Command svup-emulated opens one four-party vote-update phase with emulated
// broadcasts.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructEmulatedSVUPParties)
}
