package payment

import (
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestDummyOrdersWithClockAndSharesHistoricalEngine(t *testing.T) {
	alice, bob, donor := newTestSigner(t), newTestSigner(t), newTestSigner(t)
	ledger := NewLedger()
	stamp := time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC)
	ledger.now = func() time.Time { return stamp }
	pending := transfer(alice.address, bob.address, 150, 1)
	pending.Comment = "Lunch & coffee 🙂"
	signed := alice.sign(t, pending)
	receipt, err := ledger.Submit(signed)
	if err != nil || receipt.Status != "outstanding" || receipt.Height != 1 || receipt.TimeUTC != stamp {
		t.Fatalf("outstanding receipt: %+v, %v", receipt, err)
	}
	head, _ := ledger.Head(NetworkID)
	stamp = stamp.Add(time.Hour)
	still, _ := ledger.Head(NetworkID)
	if still != head {
		t.Fatal("reading idle ledger changed its time or height")
	}
	funding := transfer(donor.address, alice.address, 100, 2)
	if _, err := ledger.Submit(donor.sign(t, funding)); err != nil {
		t.Fatal(err)
	}
	activity, err := ledger.TransactionsAtHeight(NetworkID, alice.address, 2)
	if err != nil || len(activity.Executed) != 2 || len(activity.Outstanding) != 0 ||
		activity.Executed[0].Transaction != funding || activity.Executed[1].Transaction != pending ||
		activity.Executed[1].TimeUTC != head.TimeUTC {
		t.Fatalf("executed activity: %+v, %v", activity, err)
	}
	past, err := ledger.TransactionsAtHeight(NetworkID, alice.address, 1)
	if err != nil || len(past.Executed) != 0 || len(past.Outstanding) != 1 || past.Outstanding[0].ExecutedHeight != 0 {
		t.Fatalf("past activity exposed future execution: %+v, %v", past, err)
	}
	for h, want := range []string{"100", "100", "50"} {
		balance, err := ledger.BalanceAtHeight(NetworkID, alice.address, uint64(h))
		if err != nil || balance.Balance != want {
			t.Fatalf("balance at %d: %+v, %v", h, balance, err)
		}
	}
	retry, err := ledger.Submit(signed)
	if err != nil || retry.Status != "executed" || retry.Height != 2 {
		t.Fatalf("retry: %+v, %v", retry, err)
	}
	// Both drivers feed precisely the same deterministic transitions.
	var engine State
	engine.ApplyOrdered(&pending, head.TimeUTC)
	engine.ApplyOrdered(&funding, stamp)
	want, _ := engine.GetTransactionsAtHeight(2, alice.address)
	if !reflect.DeepEqual(want, activity.AccountTransactions) {
		t.Fatal("dummy diverged from shared engine")
	}
}

func TestDummyRetriesAreAtomicAndDeduplicateInstructions(t *testing.T) {
	alice, bob := newTestSigner(t), newTestSigner(t)
	ledger := NewLedger()
	tx := transfer(alice.address, bob.address, 10, 1)
	signed := alice.sign(t, tx)
	var wait sync.WaitGroup
	for range 40 {
		wait.Go(func() {
			receipt, err := ledger.Submit(signed)
			if err != nil || receipt.Status != "executed" || receipt.SenderBalance != "90" {
				t.Errorf("concurrent retry: %+v, %v", receipt, err)
			}
		})
	}
	wait.Wait()
	head, _ := ledger.Head(NetworkID)
	if head.Height != 1 {
		t.Fatalf("retry ordered %d records", head.Height)
	}
	// A fresh signature and JSON spelling cannot execute the same fields again.
	reencoded := alice.signBytes(t, append([]byte("\n"), signed.Payload...))
	if result, err := ledger.Submit(reencoded); err != nil || result.Height != 1 {
		t.Fatalf("encoding affected payment identity: %+v, %v", result, err)
	}
	// As in Bank, identity comprises ALL signed fields, not nonce alone.
	tx.Comment = "A different signed instruction"
	if result, err := ledger.Submit(alice.sign(t, tx)); err != nil || result.Height != 2 || result.SenderBalance != "80" {
		t.Fatalf("different signed instruction rejected: %+v, %v", result, err)
	}
}

func TestDummyConcurrentPaymentsNeverOverspend(t *testing.T) {
	alice, bob := newTestSigner(t), newTestSigner(t)
	ledger := NewLedger()
	var wait sync.WaitGroup
	for i := range 40 {
		signed := alice.sign(t, transfer(alice.address, bob.address, 10, i))
		wait.Go(func() {
			if _, err := ledger.Submit(signed); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	activity, err := ledger.TransactionsAtHeight(NetworkID, alice.address, 40)
	if err != nil || len(activity.Executed) != 10 || len(activity.Outstanding) != 30 {
		t.Fatalf("concurrent activity: %+v, %v", activity, err)
	}
	balance, _ := ledger.BalanceAtHeight(NetworkID, alice.address, 40)
	if balance.Balance != "0" {
		t.Fatalf("overspent balance: %s", balance.Balance)
	}
}

func TestDummyRejectsInvalidReadAndSignatureAndResets(t *testing.T) {
	alice, bob := newTestSigner(t), newTestSigner(t)
	ledger := NewLedger()
	if _, err := ledger.Head("OTHER"); !errors.Is(err, ErrNetwork) {
		t.Fatal(err)
	}
	if _, err := ledger.BalanceAtHeight(NetworkID, "bad", 0); !errors.Is(err, ErrInvalidAddress) {
		t.Fatal(err)
	}
	if _, err := ledger.TransactionsAtHeight(NetworkID, alice.address, 1); !errors.Is(err, ErrFutureHeight) {
		t.Fatal(err)
	}
	if _, err := ledger.Apply(VerifiedTransaction{}); !errors.Is(err, ErrInvalidTransaction) {
		t.Fatal(err)
	}
	signed := alice.sign(t, transfer(alice.address, bob.address, 10, 1))
	forged := signed
	forged.Signature = "bad"
	if _, err := ledger.Submit(forged); !errors.Is(err, ErrInvalidSignature) {
		t.Fatal(err)
	}
	if head, _ := ledger.Head(NetworkID); head.Height != 0 {
		t.Fatal("invalid input advanced ordering")
	}
	ledger.Submit(signed)
	fresh := NewLedger()
	if head, _ := fresh.Head(NetworkID); head.Height != 0 || !head.TimeUTC.IsZero() {
		t.Fatal("new dummy retained old history")
	}
	if receipt, err := fresh.Submit(signed); err != nil || receipt.SenderBalance != "90" {
		t.Fatalf("fresh dummy retained old instruction: %+v, %v", receipt, err)
	}
}

func TestDummyTimesOutOnlyWhenNewPaymentAdvancesLedger(t *testing.T) {
	alice, bob, donor := newTestSigner(t), newTestSigner(t), newTestSigner(t)
	ledger := NewLedger()
	stamp := time.Date(2026, 10, 12, 10, 0, 0, 0, time.UTC)
	clockReads := 0
	ledger.now = func() time.Time {
		clockReads++
		return stamp
	}
	pending := transfer(alice.address, bob.address, 150, 1)
	pending.ValidUntil = stamp.Add(DefaultValidity)
	signed := alice.sign(t, pending)
	first, err := ledger.Submit(signed)
	if err != nil || first.Status != "outstanding" || first.Height != 1 {
		t.Fatalf("initial receipt: %+v, %v", first, err)
	}

	// Wall time, reads, and uncertain retries cannot expire an ordered payment.
	stamp = stamp.Add(time.Hour)
	head, _ := ledger.Head(NetworkID)
	activity, _ := ledger.TransactionsAtHeight(NetworkID, alice.address, 1)
	balance, _ := ledger.BalanceAtHeight(NetworkID, alice.address, 1)
	retry, err := ledger.Submit(signed)
	if err != nil || retry != first || clockReads != 1 || head.TimeUTC != first.TimeUTC ||
		len(activity.Outstanding) != 1 || len(activity.TimedOut) != 0 || balance.Balance != "100" {
		t.Fatalf("idle access changed ledger: head %+v, activity %+v, retry %+v, clock reads %d, %v", head, activity, retry, clockReads, err)
	}

	// The new record expires the older payment before crediting its sender.
	funding := transfer(donor.address, alice.address, 100, 2)
	if receipt, err := ledger.Submit(donor.sign(t, funding)); err != nil || receipt.Status != "executed" {
		t.Fatalf("funding receipt: %+v, %v", receipt, err)
	}
	retry, err = ledger.Submit(signed)
	if err != nil || retry.Status != "timedOut" || retry.Height != 2 || retry.TimeUTC != stamp ||
		retry.SenderBalance != "200" || retry.ReceiverBalance != "100" || clockReads != 2 {
		t.Fatalf("timed-out retry: %+v, clock reads %d, %v", retry, clockReads, err)
	}
	activity, _ = ledger.TransactionsAtHeight(NetworkID, alice.address, 2)
	if len(activity.Executed) != 1 || len(activity.Outstanding) != 0 || len(activity.TimedOut) != 1 {
		t.Fatalf("current activity: %+v", activity)
	}
	timedOut := activity.TimedOut[0]
	if timedOut.Transaction != pending || timedOut.TimedOutHeight != 2 || timedOut.TimedOutTimeUTC != stamp || timedOut.ExecutedHeight != 0 {
		t.Fatalf("timeout record: %+v", timedOut)
	}
	past, _ := ledger.TransactionsAtHeight(NetworkID, alice.address, 1)
	if len(past.TimedOut) != 0 || len(past.Outstanding) != 1 ||
		past.Outstanding[0].TimedOutHeight != 0 || !past.Outstanding[0].TimedOutTimeUTC.IsZero() {
		t.Fatalf("past activity leaked timeout: %+v", past)
	}
}

func TestDummyDeadlineUsesOrderedTimeAndIncludesEquality(t *testing.T) {
	for _, delta := range []time.Duration{-time.Nanosecond, 0} {
		t.Run(delta.String(), func(t *testing.T) {
			alice, bob := newTestSigner(t), newTestSigner(t)
			ledger := NewLedger()
			stamp := time.Date(2026, 10, 12, 10, 0, 0, 0, time.UTC)
			ledger.now = func() time.Time { return stamp }
			tx := transfer(alice.address, bob.address, 10, 1)
			tx.ValidUntil = stamp.Add(delta)
			receipt, err := ledger.Submit(alice.sign(t, tx))
			wantStatus, wantBalance := "executed", "90"
			if delta < 0 {
				wantStatus, wantBalance = "timedOut", "100"
			}
			if err != nil || receipt.Status != wantStatus || receipt.SenderBalance != wantBalance || receipt.Height != 1 {
				t.Fatalf("receipt: %+v, %v", receipt, err)
			}
		})
	}
}
