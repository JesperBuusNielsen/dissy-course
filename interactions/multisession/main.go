// Command multisession opens two sibling exchanges that reuse the same message
// IDs in different sessions.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructMultisessionParties)
}
