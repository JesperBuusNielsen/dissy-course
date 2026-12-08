package examples

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
	"github.com/JesperBuusNielsen/dissy-course/protocols/tob"
)

func TestBankReplicasAgreeUnderDifferentSchedules(t *testing.T) {
	for seed := int64(0); seed < 8; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			parties, err := ConstructBankParties()
			if err != nil {
				t.Fatal(err)
			}
			randomExecution(t, connectTestParties(t, parties), seed, 12000)
			var first []tob.Transaction
			for _, party := range parties {
				assertBankExampleReplies(t, party)
				var ordered []tob.Transaction
				for _, event := range party.History("/base/bank/order") {
					if event.Kind != dissy.EventOutput || event.From.SID != "/base/bank/order" || event.MID != "egress" {
						continue
					}
					var item tob.Transaction
					if err := json.Unmarshal(event.Body, &item); err != nil {
						t.Fatal(err)
					}
					ordered = append(ordered, item)
				}
				if len(ordered) != 4 {
					t.Fatalf("%s: expected four ordered payments: %+v", party.Me(), ordered)
				}
				for i, item := range ordered {
					if item.TimeUTC.IsZero() || (i > 0 && item.TimeUTC.Before(ordered[i-1].TimeUTC)) {
						t.Fatalf("%s: absent or decreasing ledger time: %+v", party.Me(), ordered)
					}
				}
				if first == nil {
					first = ordered
				} else if !reflect.DeepEqual(first, ordered) {
					t.Fatalf("%s disagrees on the ordered transaction stream", party.Me())
				}
			}
		})
	}
}

func assertBankExampleReplies(t *testing.T, party *dissy.Party) {
	t.Helper()
	balances := party.StreamAs[bank.BalanceReply]("balances")
	for _, want := range []struct {
		height  uint64
		balance string
	}{{0, "100"}, {1, "100"}, {2, "50"}, {3, "50"}, {4, "50"}} {
		reply, ok := balances.Next()
		if !ok || reply.Height != want.height || reply.Balance == nil || reply.Balance.String() != want.balance {
			t.Fatalf("%s: balance reply = %+v, %v; want height %d, balance %s", party.Me(), reply, ok, want.height, want.balance)
		}
	}
	if extra, ok := balances.Next(); ok {
		t.Fatalf("%s: duplicate balance reply %+v", party.Me(), extra)
	}
	heights := party.StreamAs[bank.HeightReply]("heights")
	if reply, ok := heights.Next(); !ok || reply.Height != 4 || reply.RequestID != "final" {
		t.Fatalf("%s: final height reply = %+v, %v", party.Me(), reply, ok)
	}
	if extra, ok := heights.Next(); ok {
		t.Fatalf("%s: duplicate height reply %+v", party.Me(), extra)
	}
}
