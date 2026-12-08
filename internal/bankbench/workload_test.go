package bankbench

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
)

func TestGenerateSignedRing(t *testing.T) {
	const rounds, group = 2, 2
	workload, err := Generate(rounds, group)
	if err != nil {
		t.Fatal(err)
	}
	if len(workload.Accounts) != 4*group {
		t.Fatalf("got %d accounts", len(workload.Accounts))
	}
	seen := make(map[payment.Transaction]bool)
	for party, batches := range workload.Batches {
		if len(batches) != rounds {
			t.Fatalf("P%d has %d rounds", party+1, len(batches))
		}
		for _, batch := range batches {
			if len(batch) != group {
				t.Fatalf("batch has %d payments", len(batch))
			}
			for offset, signed := range batch {
				verified, err := payment.VerifyForNetwork(bank.NetworkID, signed)
				if err != nil {
					t.Fatal(err)
				}
				tx := verified.Transaction()
				if tx.Amount != 1 || tx.Sender != workload.Accounts[party*group+offset] || tx.Receiver != workload.Accounts[((party+1)%4)*group+offset] {
					t.Fatalf("wrong ring transfer: %+v", tx)
				}
				if seen[tx] {
					t.Fatalf("duplicate payment across rounds: %+v", tx)
				}
				seen[tx] = true
			}
		}
	}
}

func TestWorkloadWaitsForHeightAndVerifiesBalancesAndExecutions(t *testing.T) {
	const rounds, group = 2, 2
	workload, err := Generate(rounds, group)
	if err != nil {
		t.Fatal(err)
	}
	scheduler := dissy.NewScheduler()
	transport := dissy.NewInMemoryTransport()
	parties := make([]*dissy.Party, 4)
	for index, id := range []dissy.ID{"P1", "P2", "P3", "P4"} {
		parties[index] = NewParty(id, workload.Accounts, workload.Batches[index])
		parties[index].SetTransport(transport)
		scheduler.Attach(parties[index])
	}
	// Delay P4 completely. The other replicas must submit only their first
	// batch and retain their height requests while four-Bracha ordering waits.
	runActions(t, scheduler, func(action dissy.Action) bool { return action.Party != "P4" })
	for _, party := range parties[:3] {
		if _, ok := party.Get("progress"); ok {
			t.Fatalf("%s advanced without P4's proposal", party.Me())
		}
		if count := countSubmissions(party); count != group {
			t.Fatalf("%s submitted %d payments while waiting, want %d", party.Me(), count, group)
		}
	}
	runActions(t, scheduler, func(dissy.Action) bool { return true })
	for _, party := range parties {
		for round := 1; round <= rounds; round++ {
			progress, ok := party.NextAs[Progress]("progress")
			if !ok || progress != (Progress{round, uint64(round * 4 * group)}) {
				t.Fatalf("%s round %d progress = %+v, %v", party.Me(), round, progress, ok)
			}
		}
		if _, ok := party.Next("progress"); ok {
			t.Fatalf("%s emitted an extra progress report", party.Me())
		}
		if verified, ok := party.GetAs[bool]("verified"); !ok || !verified {
			t.Fatalf("%s did not verify every final balance, height, and execution", party.Me())
		}
		if count := countSubmissions(party); count != rounds*group {
			t.Fatalf("%s submitted %d payments", party.Me(), count)
		}
		assertSubmissionsFollowProgress(t, party, group)
	}
}

func TestExpiredRingCannotPassByKeepingBalancesAt100(t *testing.T) {
	workload, err := Generate(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	var transactions []payment.Transaction
	var stamp time.Time
	for _, batches := range workload.Batches {
		for _, signed := range batches[0] {
			verified, err := payment.VerifyForNetwork(bank.NetworkID, signed)
			if err != nil {
				t.Fatal(err)
			}
			tx := verified.Transaction()
			transactions = append(transactions, tx)
			if tx.ValidUntil.After(stamp) {
				stamp = tx.ValidUntil
			}
		}
	}
	// Model delivery delayed beyond every signed deadline, without waiting for
	// a wall clock or treating that delay as a framework failure.
	var state payment.State
	for _, tx := range transactions {
		state.ApplyOrdered(&tx, stamp.Add(time.Nanosecond))
	}
	account := workload.Accounts[0]
	balance, _ := state.GetBalanceAtHeight(state.Height, account)
	if balance.Uint64() != payment.InitialBalance {
		t.Fatalf("expired ring changed a balance: %v", balance)
	}
	activity, _ := state.GetTransactionsAtHeight(state.Height, account)
	machine := application{accounts: workload.Accounts, batches: workload.Batches[0], round: 1}
	defer func() {
		failure := recover()
		violation, ok := failure.(dissy.Violation)
		if !ok || !strings.Contains(violation.Message, "timed-out payments") {
			t.Fatalf("expired ring verification = %v, wanted a timed-out workload error", failure)
		}
	}()
	machine.checkActivity(bank.TransactionsReply{
		TransactionsRequest: bank.TransactionsRequest{RequestID: "0", Height: state.Height, Account: account},
		AccountTransactions: activity,
	})
}

func runActions(t *testing.T, scheduler *dissy.Scheduler, allow func(dissy.Action) bool) {
	t.Helper()
	random := rand.New(rand.NewSource(42))
	for count := 0; count < 10000; count++ {
		var ready []dissy.Action
		for _, action := range scheduler.Actions() {
			if allow(action) {
				ready = append(ready, action)
			}
		}
		if len(ready) == 0 {
			return
		}
		if err := scheduler.Execute(ready[random.Intn(len(ready))]); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("workload did not become idle within 10000 actions")
}

func countSubmissions(party *dissy.Party) int {
	count := 0
	for _, event := range party.History("/base") {
		if event.Kind == dissy.EventInput && event.MID == "ingress" {
			count++
		}
	}
	return count
}

func assertSubmissionsFollowProgress(t *testing.T, party *dissy.Party, group int) {
	t.Helper()
	submitted, completed := 0, 0
	for _, event := range party.History("/base") {
		if event.Kind == dissy.EventOutput && event.MID == "progress" && event.From.SID == "/base" {
			var progress Progress
			if err := json.Unmarshal(event.Body, &progress); err != nil {
				t.Fatal(err)
			}
			completed = progress.Round
		}
		if event.Kind == dissy.EventInput && event.MID == "ingress" {
			if submitted/group > completed {
				t.Fatalf("%s submitted batch %d after only %d completed rounds", party.Me(), submitted/group+1, completed)
			}
			submitted++
		}
	}
}
