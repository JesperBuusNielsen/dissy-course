package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

const chickenQuestion = "Why did the chicken cross the road?"
const chickenReply = "To get to the other side."

// questionReplyApplication is the root caller at A, B and C. A supplies the
// question. B supplies the answer after its child reports the question.
type questionReplyApplication struct {
	dissy.Ports
	started dissy.Once
}

// Activate wires the local chat child and drives it from the caller's inputs
// and observed outputs.
func (machine *questionReplyApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("chat", "QuestionReply")
		if machine.Me() == "A" {
			schedule.Input("chat", "question", chickenQuestion)
		} else {
			schedule.Input("chat", "start", true)
		}
		return
	}
	for range util.Outputs[dissy.Body](machine.Outputs, "chat", "chat") {
		if machine.Me() == "B" {
			schedule.Input("chat", "reply", chickenReply)
		}
	}
}

// questionReply is the child that sends messages between parties. Its parent
// talks through local question, reply and chat streams.
type questionReply struct {
	dissy.Ports
	started dissy.Once
}

// Activate forwards inputs to peers and outputs unread messages on chat.
// Messages seen together are visited in the Messages iterator's order.
func (machine *questionReply) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		switch machine.Me() {
		case "A":
			schedule.Listen("B", "reply")
		case "B":
			schedule.Listen("A", "question")
		case "C":
			schedule.Listen("A", "question")
			schedule.Listen("B", "reply")
		}
	}
	if machine.Me() == "A" {
		for body := range util.Inputs[dissy.Body](machine.Inputs, "question") {
			schedule.SendAll([]dissy.ID{"B", "C"}, "question", body)
		}
	}
	if machine.Me() == "B" {
		for body := range util.Inputs[dissy.Body](machine.Inputs, "reply") {
			schedule.SendAll([]dissy.ID{"A", "C"}, "reply", body)
		}
	}
	for from, mid := range machine.Messages.Unread() {
		body, _ := machine.Messages.Get(from, mid)
		schedule.Output("chat", body)
	}
}

// ConstructQuestionReplyParties prepares a question from A and a reply from B.
// B's application supplies the reply only after receiving the question through
// its child. Ordinary channels still allow C to output the reply first.
func ConstructQuestionReplyParties() []*dissy.Party {
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"A", "B", "C"} {
		library := dissy.NewLibrary()
		library.Register[questionReplyApplication]("base")
		library.Register[questionReply]("QuestionReply")
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties
}
