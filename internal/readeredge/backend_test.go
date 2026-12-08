package readeredge

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
	"github.com/JesperBuusNielsen/dissy-course/protocols/reader"
	"github.com/JesperBuusNielsen/dissy-course/wallet"
)

type edgeSigner struct {
	key     *ecdsa.PrivateKey
	public  string
	account string
}

func newEdgeSigner(t *testing.T) edgeSigner {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public := hex.EncodeToString(elliptic.Marshal(key.Curve, key.X, key.Y))
	account, err := payment.Address(public)
	if err != nil {
		t.Fatal(err)
	}
	return edgeSigner{key, public, account}
}

func (signer edgeSigner) read(t *testing.T, height uint64) payment.SignedRead {
	t.Helper()
	// Deliberately reuse this ID across accounts. Client correlation IDs are
	// not access capabilities and do not identify a globally unique operation.
	signed, err := payment.SignRead(signer.key, payment.ReadClaim{
		NID: bank.NetworkID, Account: signer.account, ReaderID: "Reader1",
		RequestID: "shared-client-id", Operation: payment.ReadBalance, Height: height,
	})
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func (signer edgeSigner) pay(t *testing.T, receiver string, amount uint64) payment.SignedPayment {
	t.Helper()
	transaction := payment.Transaction{NID: bank.NetworkID, Sender: signer.account,
		Receiver: receiver, Amount: amount, Nonce: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		ValidUntil: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)}
	payload, err := payment.SigningBytesForNetwork(bank.NetworkID, transaction)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha512.Sum384(payload)
	r, s, err := ecdsa.Sign(rand.Reader, signer.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	signature := make([]byte, 96)
	r.FillBytes(signature[:48])
	s.FillBytes(signature[48:])
	return payment.SignedPayment{Payload: payload, PublicKey: signer.public, Signature: hex.EncodeToString(signature)}
}

type persistentNetwork struct {
	reader    *dissy.Party
	backend   *Backend
	scheduler *dissy.Scheduler
	stores    []*dissy.Persist
	directory string
}

func newPersistentNetwork(t *testing.T, withBanks bool) *persistentNetwork {
	t.Helper()
	network := &persistentNetwork{reader: examples.NewReaderParty(reader.Config{ReaderID: "Reader1", NID: bank.NetworkID}),
		scheduler: dissy.NewFIFOScheduler(), directory: t.TempDir()}
	transport := dissy.NewInMemoryTransport()
	parties := []*dissy.Party{network.reader}
	if withBanks {
		for _, id := range reader.ReplicaCount(4).Servers() {
			parties = append(parties, examples.NewBankServerParty(id, bank.Config{NID: bank.NetworkID, Readers: []dissy.ID{"Reader1"}}, 4))
		}
	}
	for _, party := range parties {
		party.SetTransport(transport)
		store, err := dissy.NewPersist(filepath.Join(network.directory, string(party.Me())))
		if err != nil {
			t.Fatal(err)
		}
		if err := party.SetPersist(store); err != nil {
			t.Fatal(err)
		}
		network.stores = append(network.stores, store)
		network.scheduler.Attach(party)
	}
	t.Cleanup(func() {
		for _, store := range network.stores {
			if err := store.Close(); err != nil {
				t.Errorf("close store: %v", err)
			}
		}
	})
	network.backend = New(network.reader, bank.NetworkID)
	return network
}

func startNetwork(t *testing.T, scheduler *dissy.Scheduler) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("scheduler failed: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("scheduler did not stop")
		}
	}
	t.Cleanup(stop)
	return stop
}

// Observes that the adapter reached its waiting select, without using sleep to
// infer whether an unpersisted result would have been returned.
type waitingContext struct {
	context.Context
	waiting chan struct{}
}

func (ctx waitingContext) Done() <-chan struct{} {
	select {
	case ctx.waiting <- struct{}{}:
	default:
	}
	return ctx.Context.Done()
}

type submissionResult struct {
	value wallet.Submission
	err   error
}

func submitAsync(edge *Backend, ctx context.Context, signed payment.SignedPayment) <-chan submissionResult {
	done := make(chan submissionResult, 1)
	go func() {
		value, err := edge.Submit(ctx, signed)
		done <- submissionResult{value, err}
	}()
	return done
}

func awaitWaiting(t *testing.T, waiting <-chan struct{}, result <-chan submissionResult) {
	t.Helper()
	select {
	case <-waiting:
	case got := <-result:
		t.Fatalf("request returned before waiting for persistence: %+v", got)
	case <-time.After(10 * time.Second):
		t.Fatal("request did not reach its waiter")
	}
}

func inputCount(party *dissy.Party) int {
	count := 0
	for _, event := range party.History("/base") {
		if event.Kind == dissy.EventInput && event.From.SID == "" && event.MID == "request" {
			count++
		}
	}
	return count
}

func hasRootReply(party *dissy.Party) bool {
	for _, event := range party.History("/base") {
		if event.Kind == dissy.EventOutput && event.To.SID == "" && event.MID == "reply" {
			return true
		}
	}
	return false
}

func stepWithoutPersisting(t *testing.T, party *dissy.Party) {
	t.Helper()
	for round := 0; round < 100 && !hasRootReply(party); round++ {
		progress := false
		for _, endpoint := range party.Endpoints() {
			if party.Stepable(endpoint.SID) {
				if err := party.Step(endpoint.SID); err != nil {
					t.Fatal(err)
				}
				progress = true
			}
		}
		if !progress {
			t.Fatal("reader stopped before producing its submission acknowledgement")
		}
	}
	if !hasRootReply(party) {
		t.Fatal("reader never produced its local submission acknowledgement")
	}
}

func TestCanceledSubmissionKeepsWorkAndWaitsForDurableAcknowledgement(t *testing.T) {
	network := newPersistentNetwork(t, false)
	owner := newEdgeSigner(t)
	signed := owner.pay(t, owner.account, 1)
	ctx, cancel := context.WithCancel(context.Background())
	waiting := make(chan struct{}, 1)
	first := submitAsync(network.backend, waitingContext{ctx, waiting}, signed)
	awaitWaiting(t, waiting, first)
	cancel()
	if got := <-first; !errors.Is(got.err, context.Canceled) {
		t.Fatalf("disconnected HTTP wait = %+v", got)
	}
	if inputCount(network.reader) != 1 {
		t.Fatal("canceled wait lost or duplicated its admitted input")
	}
	stepWithoutPersisting(t, network.reader)
	if _, visible := network.reader.Get("reply"); visible {
		t.Fatal("unpersisted application acknowledgement is visible")
	}
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	waiting = make(chan struct{}, 1)
	retry := submitAsync(network.backend, waitingContext{ctx, waiting}, signed)
	awaitWaiting(t, waiting, retry)
	if _, err := network.reader.Snapshot(); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-retry:
		if got.err != nil || got.value.Status != "queued" {
			t.Fatalf("persisted retry = %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("persisted output did not wake the HTTP adapter")
	}
	if inputCount(network.reader) != 1 {
		t.Fatal("same live HTTP adapter resubmitted accepted work")
	}
	// The acknowledgment deliberately does not need a bank reply. No banks
	// exist in this test; the persisted protocol still owns the send obligations.
	if len(network.reader.Unacknowledged()) != 4 {
		t.Fatalf("missing retained forwarding obligations: %v", network.reader.Unacknowledged())
	}
}

func TestConcurrentOwnersAndRestartedAdapterKeepResultsSeparate(t *testing.T) {
	network := newPersistentNetwork(t, true)
	stop := startNetwork(t, network.scheduler)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	alice, bob := newEdgeSigner(t), newEdgeSigner(t)
	signed := alice.pay(t, bob.account, 17)
	if result, err := network.backend.Submit(ctx, signed); err != nil || result.Status != "queued" {
		t.Fatalf("submit = %+v, %v", result, err)
	}
	reads := []payment.SignedRead{alice.read(t, 1), bob.read(t, 1)}
	wantAccounts := []string{alice.account, bob.account}
	wantBalances := []string{"83", "117"}
	type result struct {
		owner int
		value payment.BalanceView
		err   error
	}
	results := make(chan result, 2)
	for i, signed := range reads {
		go func(i int, signed payment.SignedRead) {
			value, err := network.backend.Balance(ctx, signed)
			results <- result{i, value, err}
		}(i, signed)
	}
	for range reads {
		got := <-results
		if got.err != nil || got.value.Address != wantAccounts[got.owner] || got.value.Balance != wantBalances[got.owner] {
			t.Fatalf("concurrent owner result = %+v", got)
		}
	}
	stop()
	if err := network.scheduler.RunUntilIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := network.reader.Snapshot(); err != nil {
		t.Fatal(err)
	}
	for _, store := range network.stores {
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}

	// Fresh Party and adapter model process restart. No bank is connected here:
	// previously published reads must be recovered without borrowing another
	// owner's cached result, and resubmission must not forward another payment.
	restored := examples.NewReaderParty(reader.Config{ReaderID: "Reader1", NID: bank.NetworkID})
	restored.SetTransport(dissy.NewInMemoryTransport())
	store, err := dissy.NewPersist(filepath.Join(network.directory, "Reader1"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := restored.SetPersist(store); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	backend := New(restored, bank.NetworkID)
	scheduler := dissy.NewFIFOScheduler()
	scheduler.Attach(restored)
	stopRestored := startNetwork(t, scheduler)
	before := countSends(restored)
	for i, signed := range reads {
		value, err := backend.Balance(ctx, signed)
		if err != nil || value.Address != wantAccounts[i] || value.Balance != wantBalances[i] {
			t.Fatalf("recovered owner %d = %+v, %v", i, value, err)
		}
	}
	if value, err := backend.Submit(ctx, signed); err != nil || value.Status != "queued" {
		t.Fatalf("recovered submission = %+v, %v", value, err)
	}
	stopRestored()
	if err := scheduler.RunUntilIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if got := countSends(restored); got != before {
		t.Fatalf("restored retry forwarded requests again: sends %d -> %d", before, got)
	}
}

func TestRestartRecoversPendingSubmissionWithoutForwardingTwice(t *testing.T) {
	network := newPersistentNetwork(t, false)
	owner := newEdgeSigner(t)
	signed := owner.pay(t, owner.account, 1)
	ctx, cancel := context.WithCancel(context.Background())
	waiting := make(chan struct{}, 1)
	first := submitAsync(network.backend, waitingContext{ctx, waiting}, signed)
	awaitWaiting(t, waiting, first)
	cancel()
	if got := <-first; !errors.Is(got.err, context.Canceled) {
		t.Fatalf("disconnected wait = %+v", got)
	}
	// Persist the accepted ingress before any actor has consumed it. Restart
	// must preserve that pending work as well as a retry of the original bytes.
	if _, err := network.reader.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if err := network.stores[0].Close(); err != nil {
		t.Fatal(err)
	}
	restored := examples.NewReaderParty(reader.Config{ReaderID: "Reader1", NID: bank.NetworkID})
	restored.SetTransport(dissy.NewInMemoryTransport())
	store, err := dissy.NewPersist(filepath.Join(network.directory, "Reader1"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := restored.SetPersist(store); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	backend := New(restored, bank.NetworkID)
	scheduler := dissy.NewFIFOScheduler()
	scheduler.Attach(restored)
	stop := startNetwork(t, scheduler)
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if value, err := backend.Submit(ctx, signed); err != nil || value.Status != "queued" {
		t.Fatalf("restored pending submission = %+v, %v", value, err)
	}
	stop()
	if err := scheduler.RunUntilIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if got := countSends(restored); got != 4 {
		t.Fatalf("durable pending request plus HTTP retry sent %d messages, wanted one per bank", got)
	}
}

func countSends(party *dissy.Party) int {
	count := 0
	for _, endpoint := range party.Endpoints() {
		for _, event := range party.History(endpoint.SID) {
			if event.Kind == dissy.EventSend {
				count++
			}
		}
	}
	return count
}
