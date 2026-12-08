package games

import (
	"fmt"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// NotFIFO2143 observes the receiver's output interface, not network arrival
// order or the base application's boolean FIFO result. Several arrivals may
// be consumed together in one activation, in the Messages view's sorted order.
func NotFIFO2143() Check {
	receiver := dissy.Endpoint{SID: "/base/fifo", Party: "P2"}
	want := []string{"m2", "m1", "m4", "m3"}
	return func(view View) (bool, string) {
		if view.Failure() != "" {
			return false, "The execution failed. Start a fresh attempt."
		}
		endpoints := view.Endpoints()
		for _, endpoint := range endpoints {
			if view.Corrupted(endpoint.Party) {
				return false, "Complete this challenge with both parties honest."
			}
		}
		if !slices.Contains(endpoints, receiver) {
			return false, "Start the parties, then make the receiver output m2, m1, m4, m3."
		}
		count := 0
		for _, event := range view.History(receiver) {
			if event.Kind != dissy.EventOutput || event.From != receiver || event.MID != "incoming" {
				continue
			}
			body, ok := dissy.UnmarQ[string](event.Body)
			if !ok || count >= len(want) || body != want[count] {
				return false, "The output order differs from m2, m1, m4, m3. Reset and try again."
			}
			count++
		}
		if count < len(want) {
			return false, fmt.Sprintf("%d of 4 outputs are in the requested order. Next output: %s.", count, want[count])
		}
		return true, "Good work! The receiver output m2, m1, m4, m3."
	}
}
