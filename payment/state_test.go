package payment

import (
	"fmt"
	"math/big"
	"math/rand"
	"reflect"
	"slices"
	"testing"
	"time"
)

// State accepts authenticated instructions; boundary tests cover real signatures.
func instruction(from, to string, amount uint64, nonce int) Transaction {
	return Transaction{NID: "CSAUMAIN", Sender: from, Receiver: to, Amount: amount, Nonce: fmt.Sprint(nonce), ValidUntil: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func applyRecord(state *State, transaction Transaction) {
	state.ApplyOrdered(&transaction, time.Unix(int64(state.Height+1), 0))
}

func TestSettlementAlwaysChoosesGloballyOldestFundedPayment(t *testing.T) {
	var state State
	first := instruction("B", "C", 150, 1)
	second := instruction("A", "B", 150, 2)
	third := instruction("B", "D", 160, 3)
	funding := instruction("E", "A", 100, 4)
	for _, transaction := range []Transaction{first, second, third, funding} {
		applyRecord(&state, transaction)
	}
	assertExecuted(t, &state, []Transaction{funding, second, first})
	assertOutstanding(t, &state, "B", []Transaction{third})
	assertEngineBalance(t, &state, 4, "A", "50")
	assertEngineBalance(t, &state, 4, "B", "100")
	assertEngineBalance(t, &state, 4, "C", "250")
	assertEngineBalance(t, &state, 4, "D", "100")
	state.Settle()
	if state.Height != 4 || state.candidates.Len() != 0 {
		t.Fatal("quiescent settlement changed height or retained candidates")
	}
}

func TestSettlementRechecksCandidatesAndReoffersAfterNewFunding(t *testing.T) {
	var state State
	first := instruction("A", "B", 150, 1)
	second := instruction("A", "C", 160, 2)
	funding := instruction("D", "A", 100, 3)
	for _, transaction := range []Transaction{first, second, funding} {
		applyRecord(&state, transaction)
	}
	assertExecuted(t, &state, []Transaction{funding, first})
	assertOutstanding(t, &state, "A", []Transaction{second})
	// The second payment was initially a funded candidate, but the first spent
	// its balance. A later credit must put that discarded candidate back.
	more := instruction("E", "A", 100, 4)
	last := instruction("F", "A", 10, 5)
	applyRecord(&state, more)
	applyRecord(&state, last)
	assertExecuted(t, &state, []Transaction{funding, first, more, last, second})
	assertEngineBalance(t, &state, 5, "A", "0")
}

func TestHistoricalActivityKeepsOrderingTimeAndHidesFutureExecutions(t *testing.T) {
	var state State
	waiting := instruction("A", "B", 150, 1)
	funding := instruction("C", "A", 100, 2)
	applyRecord(&state, waiting)
	before, _ := state.GetTransactionsAtHeight(1, "A")
	applyRecord(&state, funding)
	past, ready := state.GetTransactionsAtHeight(1, "A")
	if !ready || !reflect.DeepEqual(past, before) || len(past.Executed) != 0 || len(past.Outstanding) != 1 {
		t.Fatalf("past activity changed: before=%+v after=%+v", before, past)
	}
	if past.Outstanding[0].ExecutedHeight != 0 || past.Outstanding[0].ExecutionIndex != 0 {
		t.Fatal("past pending view leaked later execution")
	}
	current, _ := state.GetTransactionsAtHeight(2, "A")
	if len(current.Outstanding) != 0 || len(current.Executed) != 2 {
		t.Fatalf("current activity = %+v", current)
	}
	if current.Executed[0].Transaction != funding || current.Executed[1].Transaction != waiting {
		t.Fatal("executed view sorted by ordering time instead of execution order")
	}
	if got := current.Executed[1]; got.OrderedHeight != 1 || got.ExecutedHeight != 2 || got.ExecutionIndex != 2 || !got.TimeUTC.Equal(time.Unix(1, 0)) {
		t.Fatalf("original ordering metadata was lost: %+v", got)
	}
	incoming, _ := state.GetTransactionsAtHeight(1, "B")
	if len(incoming.Executed) != 0 || len(incoming.Outstanding) != 0 {
		t.Fatal("recipient saw a payment before execution")
	}
	incoming, _ = state.GetTransactionsAtHeight(2, "B")
	if len(incoming.Executed) != 1 || incoming.Executed[0].Transaction != waiting {
		t.Fatal("recipient did not see incoming execution")
	}
	current.Executed[0].Transaction.Amount = 999
	past.Outstanding[0].Transaction.Amount = 999
	again, _ := state.GetTransactionsAtHeight(2, "A")
	if again.Executed[0].Transaction != funding || again.Executed[1].Transaction != waiting {
		t.Fatal("activity exposed mutable internal data")
	}
	assertEngineBalance(t, &state, 1, "A", "100")
	assertEngineBalance(t, &state, 2, "A", "50")
	if len(state.accounts["A"].history) != 1 {
		t.Fatal("cascade did not coalesce balance changes at one height")
	}
}

func TestOrderedInvalidAndDuplicateRecordsAdvanceHeightWithoutReplacingMetadata(t *testing.T) {
	var state State
	waiting := instruction("A", "B", 150, 1)
	applyRecord(&state, waiting)
	state.ApplyOrdered(nil, time.Unix(2, 0))
	applyRecord(&state, waiting)
	if state.Height != 3 {
		t.Fatalf("height=%d, want 3", state.Height)
	}
	assertOutstanding(t, &state, "A", []Transaction{waiting})
	record, ok := state.TransactionRecordFor(waiting)
	if !ok || record.OrderedHeight != 1 || !record.TimeUTC.Equal(time.Unix(1, 0)) {
		t.Fatalf("duplicate changed first admission: %+v", record)
	}
	for height := uint64(1); height <= 3; height++ {
		stamp, ready := state.TimeAtHeight(height)
		if !ready || !stamp.Equal(time.Unix(int64(height), 0)) {
			t.Fatalf("time at %d = %v, ready %v", height, stamp, ready)
		}
	}
	funding := instruction("C", "A", 100, 4)
	applyRecord(&state, funding)
	applyRecord(&state, waiting)
	assertExecuted(t, &state, []Transaction{funding, waiting})
	assertOutstanding(t, &state, "A", nil)
	// The shared engine's identity is all signed fields, not nonce alone.
	different := waiting
	different.Amount = 10
	applyRecord(&state, different)
	assertExecuted(t, &state, []Transaction{funding, waiting, different})
	assertEngineBalance(t, &state, 6, "A", "40")
}

func TestUnknownFutureSelfPaymentsAndDetachedResults(t *testing.T) {
	var state State
	assertEngineBalance(t, &state, 0, "unknown", "100")
	activity, ok := state.GetTransactionsAtHeight(0, "unknown")
	if !ok || activity.Executed == nil || activity.Outstanding == nil || activity.TimedOut == nil || len(state.accounts) != 0 {
		t.Fatal("empty read must return arrays without creating an account")
	}
	stamp, ok := state.TimeAtHeight(0)
	if !ok || !stamp.IsZero() {
		t.Fatal("height zero has a fabricated ledger time")
	}
	if _, ok := state.TimeAtHeight(1); ok {
		t.Fatal("future time reported ready")
	}
	if _, ok := state.GetTransactionsAtHeight(1, "A"); ok {
		t.Fatal("future activity reported ready")
	}
	if balance, ok := state.GetBalanceAtHeight(1, "A"); ok || balance != nil {
		t.Fatal("future balance reported ready")
	}
	self := instruction("A", "A", 100, 1)
	applyRecord(&state, self)
	applyRecord(&state, instruction("A", "B", 30, 2))
	applyRecord(&state, instruction("B", "A", 10, 3))
	for height, want := range []string{"100", "100", "70", "80"} {
		assertEngineBalance(t, &state, uint64(height), "A", want)
	}
	activity, _ = state.GetTransactionsAtHeight(1, "A")
	if len(activity.Executed) != 1 || len(state.accounts["A"].history) != 2 {
		t.Fatal("self-payment should execute once without changing a balance")
	}
	balance, _ := state.GetBalanceAtHeight(2, "A")
	balance.SetInt64(999)
	assertEngineBalance(t, &state, 2, "A", "70")
	executed := state.Transactions()
	executed[0].Amount = 1
	if state.Transactions()[0] != self {
		t.Fatal("Transactions exposed its internal slice")
	}
	applyRecord(&state, instruction("A", "A", 81, 4))
	if len(state.Transactions()) != 3 {
		t.Fatal("unfunded self-payment executed")
	}
}

func TestAccountBalancesCanGrowBeyondMachineIntegerRange(t *testing.T) {
	var state State
	large, _ := new(big.Int).SetString("18446744073709551615", 10)
	state.recordBalance("B", large)
	applyRecord(&state, instruction("A", "B", 1, 1))
	assertEngineBalance(t, &state, 1, "B", "18446744073709551616")
	applyRecord(&state, instruction("B", "C", MaxAmount, 2))
	assertEngineBalance(t, &state, 2, "B", "18437736874454810625")
	assertEngineBalance(t, &state, 2, "C", "9007199254741091")
}

// The reference repeatedly scans the complete global list from its beginning.
// It has no account index or priority queue, independently checking that the
// indexed implementation preserves the agreed globally-oldest-funded rule.
func TestAccountIndexesMatchGlobalPriorityAndHistoricalPrefixes(t *testing.T) {
	for seed := int64(0); seed < 30; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			random := rand.New(rand.NewSource(seed))
			var state State
			var pending, executed, timedOut, submitted []Transaction
			seen := make(map[Transaction]bool)
			balances := map[string]int64{"A": 100, "B": 100, "C": 100, "D": 100}
			type snapshot struct {
				balances [4]string
				activity [4]AccountTransactions
			}
			var snapshots []snapshot
			for index := 0; index < 100; index++ {
				transaction := instruction(string(rune('A'+random.Intn(4))), string(rune('A'+random.Intn(4))), uint64(1+random.Intn(220)), index)
				transaction.ValidUntil = time.Unix(int64(index+random.Intn(20)-2), 0).UTC()
				if index > 0 && random.Intn(5) == 0 {
					transaction = submitted[random.Intn(len(submitted))]
				}
				submitted = append(submitted, transaction)
				stamp := time.Unix(int64(index+1), 0)
				pending = slices.DeleteFunc(pending, func(item Transaction) bool {
					if item.ValidUntil.Before(stamp) {
						timedOut = append(timedOut, item)
						return true
					}
					return false
				})
				if !seen[transaction] {
					seen[transaction] = true
					if transaction.ValidUntil.Before(stamp) {
						timedOut = append(timedOut, transaction)
					} else {
						pending = append(pending, transaction)
					}
				}
				for {
					next := -1
					for i, candidate := range pending {
						if balances[candidate.Sender] >= int64(candidate.Amount) {
							next = i
							break
						}
					}
					if next == -1 {
						break
					}
					item := pending[next]
					pending = slices.Delete(pending, next, next+1)
					balances[item.Sender] -= int64(item.Amount)
					balances[item.Receiver] += int64(item.Amount)
					executed = append(executed, item)
				}
				applyRecord(&state, transaction)
				if !slices.Equal(state.Transactions(), executed) {
					t.Fatalf("execution order differs at height %d", state.Height)
				}
				var saved snapshot
				for i, account := range []string{"A", "B", "C", "D"} {
					assertEngineBalance(t, &state, state.Height, account, fmt.Sprint(balances[account]))
					var waiting []Transaction
					for _, item := range pending {
						if item.Sender == account {
							waiting = append(waiting, item)
						}
					}
					assertOutstanding(t, &state, account, waiting)
					var expired []Transaction
					for _, item := range timedOut {
						if item.Sender == account {
							expired = append(expired, item)
						}
					}
					activity, _ := state.GetTransactionsAtHeight(state.Height, account)
					if got := instructionsFromRecords(activity.TimedOut); !slices.Equal(got, expired) {
						t.Fatalf("timeout order differs at height %d for %s: got %v, want %v", state.Height, account, got, expired)
					}
					balance, _ := state.GetBalanceAtHeight(state.Height, account)
					saved.balances[i] = balance.String()
					saved.activity[i], _ = state.GetTransactionsAtHeight(state.Height, account)
				}
				snapshots = append(snapshots, saved)
			}
			if state.Height != 100 {
				t.Fatalf("height counts %d of 100 records", state.Height)
			}
			for index, saved := range snapshots {
				for i, account := range []string{"A", "B", "C", "D"} {
					assertEngineBalance(t, &state, uint64(index+1), account, saved.balances[i])
					activity, _ := state.GetTransactionsAtHeight(uint64(index+1), account)
					if !reflect.DeepEqual(activity, saved.activity[i]) {
						t.Fatalf("activity changed after height %d for %s", index+1, account)
					}
				}
			}
		})
	}
}

func assertEngineBalance(t *testing.T, state *State, height uint64, account, want string) {
	t.Helper()
	got, ready := state.GetBalanceAtHeight(height, account)
	if !ready || got.String() != want {
		t.Fatalf("balance of %s at %d = %v, ready %t; want %s", account, height, got, ready, want)
	}
}

func assertExecuted(t *testing.T, state *State, want []Transaction) {
	t.Helper()
	if got := state.Transactions(); !slices.Equal(got, want) {
		t.Fatalf("executed = %v; want %v", got, want)
	}
}

func assertOutstanding(t *testing.T, state *State, account string, want []Transaction) {
	t.Helper()
	activity, ready := state.GetTransactionsAtHeight(state.Height, account)
	var got []Transaction
	for _, entry := range activity.Outstanding {
		got = append(got, entry.Transaction)
	}
	if !ready || !slices.Equal(got, want) {
		t.Fatalf("outstanding %s = %v; want %v", account, got, want)
	}
}
