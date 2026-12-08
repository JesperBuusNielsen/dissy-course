// Command causal-present opens the five-party message pattern for exploring the
// causal present in Figure 5.1.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructCausalPresentParties, explorers.Options{
		View:    explorers.InitialView("causal-present"),
		Lecture: true,
	})
}
