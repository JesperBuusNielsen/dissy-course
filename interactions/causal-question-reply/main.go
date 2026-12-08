// Command causal-question-reply opens the question-and-reply exercise with a
// causal-delivery child at each party.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructCausalQuestionReplyParties, explorers.Options{
		View: explorers.InitialView("causal-question-reply"),
		Game: explorers.LocalPractice("Causal question and reply", games.CausalQuestionReply(), games.CausalQuestionReplyProgress),
	})
}
