// Command reply-before-question opens the ordinary-channel exercise in which C
// can see a reply before its question.
package main

import (
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	explorers.Main(examples.ConstructQuestionReplyParties, explorers.Options{
		View: explorers.InitialView("reply-before-question"),
		Game: explorers.LocalPractice("Reply before question", games.ReplyBeforeQuestion()),
	})
}
