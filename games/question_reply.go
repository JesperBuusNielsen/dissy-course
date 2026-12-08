package games

import (
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// ReplyBeforeQuestion checks C's output order, rather than the order in which
// the network delivers messages. C may consume several arrivals in one step.
func ReplyBeforeQuestion() Check {
	receiver := dissy.Endpoint{SID: "/base/chat", Party: "C"}
	want := []string{"To get to the other side.", "Why did the chicken cross the road?"}
	return func(view View) (bool, string) {
		if view.Failure() != "" {
			return false, "The execution failed. Start a fresh attempt."
		}
		for _, party := range []dissy.ID{"A", "B", "C"} {
			if view.Corrupted(party) {
				return false, "Keep all three parties honest."
			}
		}
		if !slices.Contains(view.Endpoints(), receiver) {
			return false, "Start the parties, then make C output the reply before the question."
		}
		count := 0
		for _, event := range view.History(receiver) {
			if event.Kind != dissy.EventOutput || event.From != receiver || event.MID != "chat" {
				continue
			}
			body, ok := dissy.UnmarQ[string](event.Body)
			if !ok || count >= len(want) || body != want[count] {
				return false, "C did not output the reply before the question. Reset and try again."
			}
			count++
		}
		if count == 0 {
			return false, "Make C output B's reply before A's question."
		}
		if count == 1 {
			return false, "C has output the reply. Now let C output the question."
		}
		return true, "Good work! C output the reply before the question."
	}
}
