package examples

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
)

func recoverableBank(t *testing.T) *testExecution {
	t.Helper()
	parties, err := ConstructBankParties()
	if err != nil {
		t.Fatal(err)
	}
	run := &testExecution{parties: parties, scheduler: dissy.NewFIFOScheduler()}
	transport := dissy.NewInMemoryTransport()
	for _, party := range parties {
		party.SetTransport(transport)
		persist, err := dissy.NewPersist(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := persist.Close(); err != nil {
				t.Error(err)
			}
		})
		if err := party.SetPersist(persist); err != nil {
			t.Fatal(err)
		}
		run.scheduler.Attach(party)
	}
	return run
}

func bankHistories(party *dissy.Party) map[dissy.SID][]dissy.Event {
	histories := make(map[dissy.SID][]dissy.Event)
	for _, endpoint := range party.Endpoints() {
		histories[endpoint.SID] = party.History(endpoint.SID)
	}
	return histories
}

func replayBank(t *testing.T, party *dissy.Party) {
	t.Helper()
	for count := 0; party.Recovery() != nil; count++ {
		if count == 1000 {
			t.Fatal("bank replay did not finish")
		}
		actions := party.Actions()
		if len(actions) == 0 {
			t.Fatal("recovering bank has no replay action")
		}
		// Reconstruct descendants before ancestors, exercising recorded ingress
		// and stream cursors instead of re-routing the same local effects.
		var replay *dissy.Action
		for i := len(actions) - 1; i >= 0; i-- {
			if actions[i].Kind == dissy.ActionReplay {
				replay = &actions[i]
				break
			}
		}
		if replay == nil {
			t.Fatal("recovering bank offered no replay")
		}
		if err := party.Execute(*replay); err != nil {
			t.Fatal(err)
		}
	}
}

func checkBankRecoveryOutputs(t *testing.T, parties []*dissy.Party) {
	t.Helper()
	for _, party := range parties {
		balances := party.StreamAs[bank.BalanceReply]("balances")
		for i, expected := range []struct {
			height  uint64
			balance string
		}{{0, "100"}, {1, "100"}, {2, "50"}, {3, "50"}, {4, "50"}} {
			reply, ok := balances.Next()
			if !ok || reply.Height != expected.height || reply.Balance == nil || reply.Balance.String() != expected.balance {
				t.Fatalf("%s historical reply %d = %+v, %v; want height %d balance %s", party.Me(), i, reply, ok, expected.height, expected.balance)
			}
		}
		if extra, ok := balances.Next(); ok {
			t.Fatalf("%s duplicated a historical read: %+v", party.Me(), extra)
		}
		heights := party.StreamAs[bank.HeightReply]("heights")
		reply, ok := heights.Next()
		if !ok || reply.RequestID != "final" || reply.Height != 4 || reply.TimeUTC.IsZero() {
			t.Fatalf("%s final height = %+v, %v; want exactly four ordered payments", party.Me(), reply, ok)
		}
		if extra, ok := heights.Next(); ok {
			t.Fatalf("%s duplicated the final height reply: %+v", party.Me(), extra)
		}
	}
}

func TestBankCrashReplaysHistoricalBalancesWithoutDuplicatePayments(t *testing.T) {
	run := recoverableBank(t)
	if err := run.scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	checkBankRecoveryOutputs(t, run.parties)
	before := make(map[dissy.ID]map[dissy.SID][]dissy.Event)
	for _, party := range run.parties {
		before[party.Me()] = bankHistories(party)
		if err := party.Crash(); err != nil {
			t.Fatal(err)
		}
	}
	for _, party := range run.parties {
		replayBank(t, party)
		if got := bankHistories(party); !reflect.DeepEqual(got, before[party.Me()]) {
			t.Fatalf("%s replay changed committed actor histories", party.Me())
		}
	}
	if err := run.scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	checkBankRecoveryOutputs(t, run.parties)
	for _, party := range run.parties {
		if got := bankHistories(party); !reflect.DeepEqual(got, before[party.Me()]) {
			t.Fatalf("%s produced new effects after replay of an idle bank", party.Me())
		}
	}
}

func bankReportedHeight(party *dissy.Party, height uint64) bool {
	for _, event := range party.History("/base/bank") {
		if event.Kind != dissy.EventOutput || event.MID != "GetBalance" {
			continue
		}
		var reply bank.BalanceReply
		if json.Unmarshal(event.Body, &reply) == nil && reply.Height == height {
			return true
		}
	}
	return false
}

func TestBankCrashDiscardsVolatileFundingAndResumesPendingReads(t *testing.T) {
	run := recoverableBank(t)
	first := run.party("P1")
	// Stop exactly after Bank applies phase one, before the application consumes
	// its height-three reply and submits the second phase's funding payment.
	for count := 0; !bankReportedHeight(first, 3); count++ {
		if count == 10000 {
			t.Fatal("phase one did not finish")
		}
		actions := run.scheduler.Actions()
		if len(actions) == 0 {
			pending := false
			for _, party := range run.parties {
				if party.PersistencePending() {
					pending = true
					if _, err := party.Snapshot(); err != nil {
						t.Fatal(err)
					}
				}
			}
			if !pending && len(run.scheduler.Actions()) == 0 {
				t.Fatal("bank became idle before finishing phase one")
			}
			continue
		}
		if err := run.scheduler.Execute(actions[0]); err != nil {
			t.Fatal(err)
		}
	}
	for _, party := range run.parties {
		if _, err := party.Snapshot(); err != nil {
			t.Fatal(err)
		}
	}
	durable := bankHistories(first)
	for _, sid := range []dissy.SID{"/base", "/base/bank", "/base/bank/order"} {
		if err := first.Step(sid); err != nil {
			t.Fatal(err)
		}
	}
	if reflect.DeepEqual(bankHistories(first), durable) {
		t.Fatal("test did not create a volatile funding proposal")
	}
	if err := first.Crash(); err != nil {
		t.Fatal(err)
	}
	replayBank(t, first)
	if got := bankHistories(first); !reflect.DeepEqual(got, durable) {
		t.Fatal("replay retained the volatile funding submission")
	}
	if err := run.scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	checkBankRecoveryOutputs(t, run.parties)
}
