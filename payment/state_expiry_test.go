package payment

import (
	"reflect"
	"testing"
	"time"
)

func TestExpiryRunsBeforeTheFundingCascade(t *testing.T) {
	for _, at := range []int64{5, 6} {
		t.Run(time.Unix(at, 0).Format("05"), func(t *testing.T) {
			var state State
			waiting := instruction("A", "B", 150, 1)
			waiting.ValidUntil = time.Unix(5, 0).UTC()
			state.ApplyOrdered(&waiting, time.Unix(1, 0))
			before, _ := state.GetTransactionsAtHeight(1, "A")
			funding := instruction("C", "A", 100, 2)
			state.ApplyOrdered(&funding, time.Unix(at, 0))
			current, _ := state.GetTransactionsAtHeight(2, "A")
			if len(current.Outstanding) != 0 {
				t.Fatal("payment remained outstanding after execution or timeout")
			}
			if at == 5 {
				assertExecuted(t, &state, []Transaction{funding, waiting})
				assertEngineBalance(t, &state, 2, "A", "50")
				if len(current.TimedOut) != 0 {
					t.Fatal("payment at its exact deadline timed out")
				}
			} else {
				assertExecuted(t, &state, []Transaction{funding})
				assertEngineBalance(t, &state, 2, "A", "200")
				if len(current.TimedOut) != 1 || current.TimedOut[0].TimedOutHeight != 2 || !current.TimedOut[0].TimedOutTimeUTC.Equal(time.Unix(at, 0)) {
					t.Fatalf("timeout did not record its observing ledger step: %+v", current)
				}
			}
			past, _ := state.GetTransactionsAtHeight(1, "A")
			if !reflect.DeepEqual(past, before) {
				t.Fatal("execution or timeout changed historical outstanding activity")
			}
			state.ApplyOrdered(nil, time.Unix(10, 0))
			if at == 5 {
				current, _ = state.GetTransactionsAtHeight(3, "A")
				if len(current.TimedOut) != 0 {
					t.Fatal("an already executed payment later timed out")
				}
			}
		})
	}
}

func TestExpiredArrivalCannotExecuteEvenWhenFunded(t *testing.T) {
	var state State
	transaction := instruction("A", "B", 10, 1)
	transaction.ValidUntil = time.Unix(5, 0).UTC()
	state.ApplyOrdered(&transaction, time.Unix(6, 0))
	assertExecuted(t, &state, nil)
	assertOutstanding(t, &state, "A", nil)
	assertEngineBalance(t, &state, 1, "A", "100")
	activity, _ := state.GetTransactionsAtHeight(1, "A")
	if len(activity.TimedOut) != 1 || activity.TimedOut[0].TimedOutHeight != activity.TimedOut[0].OrderedHeight {
		t.Fatalf("expired arrival was not immediately timed out: %+v", activity)
	}
	incoming, _ := state.GetTransactionsAtHeight(1, "B")
	if len(incoming.TimedOut) != 0 || len(incoming.Executed) != 0 {
		t.Fatal("receiver saw a payment which never executed")
	}
}

func TestRejectedAndDuplicateRecordsAlsoExpireOutstanding(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		var state State
		waiting := instruction("A", "B", 150, 1)
		waiting.ValidUntil = time.Unix(2, 0).UTC()
		state.ApplyOrdered(&waiting, time.Unix(1, 0))
		var next *Transaction
		if duplicate {
			next = &waiting
		}
		state.ApplyOrdered(next, time.Unix(3, 0))
		first, _ := state.TransactionRecordFor(waiting)
		if first.TimedOutHeight != 2 || first.OrderedHeight != 1 {
			t.Fatalf("record duplicate=%v did not expire outstanding: %+v", duplicate, first)
		}
		state.ApplyOrdered(&waiting, time.Unix(4, 0))
		funding := instruction("C", "A", 100, 2)
		state.ApplyOrdered(&funding, time.Unix(5, 0))
		last, _ := state.TransactionRecordFor(waiting)
		if !reflect.DeepEqual(first, last) {
			t.Fatal("retry or funding resurrected or re-timed a timed-out payment")
		}
		assertExecuted(t, &state, []Transaction{funding})
		activity, _ := state.GetTransactionsAtHeight(4, "A")
		activity.TimedOut[0].Transaction.Amount = 1
		if detached, _ := state.TransactionRecordFor(waiting); detached.Transaction.Amount != 150 {
			t.Fatal("timed-out view exposed mutable state")
		}
	}
}

func TestEquivalentDeadlineSpellingsDoNotCreateAnotherPayment(t *testing.T) {
	var state State
	original := instruction("A", "B", 150, 1)
	alias := original
	alias.ValidUntil = original.ValidUntil.In(time.FixedZone("elsewhere", 3600))
	state.ApplyOrdered(&original, time.Unix(1, 0))
	state.ApplyOrdered(&alias, time.Unix(2, 0))
	if len(state.seen) != 1 || state.Height != 2 {
		t.Fatal("equivalent deadline created a distinct payment or lost ordered height")
	}
	if record, ok := state.TransactionRecordFor(alias); !ok || record.OrderedHeight != 1 {
		t.Fatal("record lookup did not normalize the deadline")
	}
}

func instructionsFromRecords(records []TransactionRecord) []Transaction {
	result := make([]Transaction, len(records))
	for i := range records {
		result[i] = records[i].Transaction
	}
	return result
}
