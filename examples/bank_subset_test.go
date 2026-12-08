package examples

import (
	"fmt"
	"reflect"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/tob"
)

func TestThreeBrachaBankKeepsHistoricalReads(t *testing.T) {
	for _, active := range []int{4, 3} {
		for seed := int64(0); seed < 3; seed++ {
			t.Run(fmt.Sprintf("active%d/seed%d", active, seed), func(t *testing.T) {
				parties, err := ConstructThreeBrachaBankParties()
				if err != nil {
					t.Fatal(err)
				}
				// With three active replicas, P4 never takes a step or sends a
				// packet. The unchanged application must still reach height four.
				parties = parties[:active]
				randomExecution(t, connectTestParties(t, parties), seed, 100000)
				var first []tob.Transaction
				for _, party := range parties {
					assertBankExampleReplies(t, party)
					var ordered []tob.Transaction
					for _, event := range party.History("/base/bank/order") {
						if event.Kind == dissy.EventOutput && event.From.SID == "/base/bank/order" && event.MID == "egress" {
							ordered = append(ordered, dissy.Unmar[tob.Transaction](event.Body))
						}
					}
					if len(ordered) != 4 {
						t.Fatalf("%s: got %d ordered records, want four", party.Me(), len(ordered))
					}
					for i, item := range ordered {
						if item.TimeUTC.IsZero() || (i > 0 && item.TimeUTC.Before(ordered[i-1].TimeUTC)) {
							t.Fatalf("%s: absent or decreasing ledger time: %+v", party.Me(), ordered)
						}
					}
					if first == nil {
						first = ordered
					} else if !reflect.DeepEqual(first, ordered) {
						t.Fatalf("%s disagrees on ordered payments or ledger time", party.Me())
					}
				}
			})
		}
	}
}
