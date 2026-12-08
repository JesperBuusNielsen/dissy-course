// Command causal-forgotten-sends opens the causal-delivery variant that forgets
// a local send before its self-copy arrives.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructCausalForgottenSendsParties, explorers.Options{
		View:  explorers.InitialView("causal-forgotten-sends"),
		Game:  explorers.LocalPractice("Forgetting local sends", games.CausalForgottenSendDeadlock()),
		Setup: explorers.InitialSetup("causal-forgotten-sends"),
	})
}
