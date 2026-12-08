package bank

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"testing"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
	"github.com/JesperBuusNielsen/dissy-course/protocols/tob"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

type bankSigner struct {
	key     *ecdsa.PrivateKey
	public  string
	account string
}

func newBankSigner(t *testing.T) bankSigner {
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
	return bankSigner{key, public, account}
}

func (signer bankSigner) pay(t *testing.T, to string, amount uint64, nonce int) payment.SignedPayment {
	t.Helper()
	transaction := payment.Transaction{NID: NetworkID, Sender: signer.account, Receiver: to, Amount: amount, Nonce: fmt.Sprintf("%064x", nonce), ValidUntil: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)}
	data, err := payment.SigningBytesForNetwork(NetworkID, transaction)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha512.Sum384(data)
	r, s, err := ecdsa.Sign(rand.Reader, signer.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	signature := make([]byte, 96)
	r.FillBytes(signature[:48])
	s.FillBytes(signature[48:])
	return payment.SignedPayment{Payload: data, PublicKey: signer.public, Signature: hex.EncodeToString(signature)}
}

type bankInput struct {
	mid  dissy.ID
	body any
}

type bankApplication struct {
	dissy.Ports
	started dissy.Once
	initial []bankInput
	later   []bankInput
}

func (machine *bankApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("bank", "Bank")
		schedule.Input("bank", "config", Config{NID: NetworkID})
		for _, input := range machine.initial {
			schedule.Input("bank", input.mid, input.body)
		}
		if len(machine.later) != 0 {
			schedule.Type("pulse", "Pulse")
			schedule.Input("pulse", "start", true)
		}
	}
	if _, ready := machine.Outputs.Next("pulse", "tick"); ready {
		for _, input := range machine.later {
			schedule.Input("bank", input.mid, input.body)
		}
	}
	for _, mid := range []dissy.ID{"GetHeight", "GetBalance", "GetTransactions"} {
		for body := range util.Outputs[dissy.Body](machine.Outputs, "bank", mid) {
			schedule.Output(mid, body)
		}
	}
}

type bankPulse struct{ dissy.Ports }

func (*bankPulse) Activate(schedule *dissy.Schedule) {
	schedule.Output("tick", true)
	schedule.Terminate()
}

// scriptedOrder preserves a fixed ordered stream while varying its output
// grouping. This tests the bank's boundary contract independently of Bracha.
type scriptedOrder struct {
	dissy.Ports
	chunks    [][]tob.Transaction
	next      int
	submitted []tob.Transaction
}

func (machine *scriptedOrder) Activate(schedule *dissy.Schedule) {
	for item := range util.Inputs[tob.Transaction](machine.Inputs, "ingress") {
		machine.submitted = append(machine.submitted, item)
	}
	if machine.next < len(machine.chunks) {
		for _, item := range machine.chunks[machine.next] {
			schedule.Output("egress", item)
		}
		machine.next++
	}
}

func scriptedBank(initial []bankInput, chunks [][]tob.Transaction) (*dissy.Party, *dissy.Scheduler, *Bank, *scriptedOrder) {
	bank := &Bank{}
	order := &scriptedOrder{chunks: chunks}
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() *bankApplication { return &bankApplication{initial: initial} })
	library.RegisterFactory("Bank", func() *Bank { return bank })
	library.RegisterFactory("TOB", func() *scriptedOrder { return order })
	party := dissy.NewParty("P1", library)
	party.SetTransport(dissy.NewInMemoryTransport())
	scheduler := dissy.NewFIFOScheduler()
	scheduler.Attach(party)
	return party, scheduler, bank, order
}

func bankStep(t *testing.T, scheduler *dissy.Scheduler, party dissy.ID, sid dissy.SID) {
	t.Helper()
	if err := scheduler.Execute(dissy.Action{Kind: dissy.ActionStep, Party: party, SID: sid}); err != nil {
		t.Fatal(err)
	}
}

func bankIdle(t *testing.T, scheduler *dissy.Scheduler) {
	t.Helper()
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestBankSettlesEachRecordRegardlessOfActivationGrouping(t *testing.T) {
	a, b, c, d := newBankSigner(t), newBankSigner(t), newBankSigner(t), newBankSigner(t)
	first := a.pay(t, b.account, 150, 1)
	funding := c.pay(t, a.account, 100, 2)
	competing := a.pay(t, d.account, 100, 3)
	stream := []tob.Transaction{tob.Payment(first), timedPayment(funding, 1), timedPayment(competing, 2)}
	for _, grouped := range []bool{false, true} {
		t.Run(fmt.Sprintf("grouped=%t", grouped), func(t *testing.T) {
			chunks := [][]tob.Transaction{stream}
			if !grouped {
				chunks = nil
				for _, item := range stream {
					chunks = append(chunks, []tob.Transaction{item})
				}
			}
			_, scheduler, bank, _ := scriptedBank(nil, chunks)
			bankStep(t, scheduler, "P1", "/base")
			bankStep(t, scheduler, "P1", "/base/bank")
			for range chunks {
				bankStep(t, scheduler, "P1", "/base/bank/order")
				bankStep(t, scheduler, "P1", "/base/bank")
			}
			bankIdle(t, scheduler)
			assertTransactions(t, bank.state.Transactions(), []payment.Transaction{unpackPayment(t, funding), unpackPayment(t, first)})
			assertTransactions(t, outstandingAt(t, &bank.state, a.account), []payment.Transaction{unpackPayment(t, competing)})
			assertStateBalance(t, &bank.state, 1, a.account, "100")
			assertStateBalance(t, &bank.state, 2, a.account, "50")
			assertStateBalance(t, &bank.state, 2, b.account, "250")
			assertStateBalance(t, &bank.state, 2, d.account, "100")
		})
	}
}

func TestBankRetainsFutureReadWithoutBlockingReadyReads(t *testing.T) {
	a, b := newBankSigner(t), newBankSigner(t)
	first := a.pay(t, b.account, 10, 1)
	second := a.pay(t, b.account, 20, 2)
	initial := []bankInput{
		{"GetBalance", BalanceRequest{RequestID: "future", Height: 2, Account: a.account}},
		{"GetBalance", BalanceRequest{RequestID: "now", Height: 0, Account: a.account}},
		{"GetHeight", HeightRequest{RequestID: "height"}},
	}
	chunks := [][]tob.Transaction{{tob.Payment(first)}, {timedPayment(second, 1)}}
	party, scheduler, bank, _ := scriptedBank(initial, chunks)
	bankStep(t, scheduler, "P1", "/base")
	bankStep(t, scheduler, "P1", "/base/bank")
	bankStep(t, scheduler, "P1", "/base")
	now, ok := party.NextAs[BalanceReply]("GetBalance")
	if !ok || now.RequestID != "now" || now.Balance.String() != "100" {
		t.Fatalf("ready read behind future read: %#v, %t", now, ok)
	}
	height, ok := party.NextAs[HeightReply]("GetHeight")
	if !ok || height.RequestID != "height" || height.Height != 0 {
		t.Fatalf("height read: %#v, %t", height, ok)
	}
	for i := range chunks {
		bankStep(t, scheduler, "P1", "/base/bank/order")
		bankStep(t, scheduler, "P1", "/base/bank")
		if i == 0 {
			if len(bank.reads) != 1 {
				t.Fatal("future read was discarded before its height")
			}
			if _, ok := party.Next("GetBalance"); ok {
				t.Fatal("future read completed before its ordered record")
			}
		}
		if i == 0 && bank.state.Height != 1 {
			t.Fatal("first ordered record did not advance height")
		}
	}
	bankIdle(t, scheduler)
	future, ok := party.NextAs[BalanceReply]("GetBalance")
	if !ok || future.RequestID != "future" || future.Height != 2 || future.Balance.String() != "70" {
		t.Fatalf("retained read = %#v, %t", future, ok)
	}
	if _, ok := party.Next("GetBalance"); ok {
		t.Fatal("retained read answered repeatedly")
	}
}

func TestBankFiltersBothTrustBoundariesAndDeduplicatesSignedInstructions(t *testing.T) {
	a, b := newBankSigner(t), newBankSigner(t)
	valid := a.pay(t, b.account, 10, 1)
	forged := valid
	forged.Payload = append([]byte(nil), valid.Payload...)
	forged.Payload = []byte(strings.Replace(string(forged.Payload), `"amount":10`, `"amount":20`, 1))
	// ECDSA's other valid signature for the same instruction must not replay it.
	duplicate := valid
	bytes, _ := hex.DecodeString(valid.Signature)
	s := new(big.Int).SetBytes(bytes[48:])
	s.Sub(elliptic.P384().Params().N, s).FillBytes(bytes[48:])
	duplicate.Signature = hex.EncodeToString(bytes)
	if _, err := payment.VerifyForNetwork(NetworkID, duplicate); err != nil {
		t.Fatal(err)
	}
	initial := []bankInput{{"ingress", forged}, {"ingress", tob.Transaction{TimeUTC: time.Now().UTC()}}, {"ingress", valid}}
	chunks := [][]tob.Transaction{{tob.Payment(forged), tob.Payment(valid), timedPayment(duplicate, 1)}}
	_, scheduler, bank, order := scriptedBank(initial, chunks)
	bankIdle(t, scheduler)
	if len(order.submitted) != 1 || order.submitted[0].SignedPayment == nil || !reflect.DeepEqual(*order.submitted[0].SignedPayment, valid) {
		t.Fatalf("invalid client ingress reached TOB: %#v", order.submitted)
	}
	assertTransactions(t, bank.state.Transactions(), []payment.Transaction{unpackPayment(t, valid)})
	if bank.state.Height != 3 {
		t.Fatalf("rejected and duplicate records must count: height=%d", bank.state.Height)
	}
	assertStateBalance(t, &bank.state, 1, a.account, "100")
	assertStateBalance(t, &bank.state, 2, a.account, "90")
	assertStateBalance(t, &bank.state, 3, b.account, "110")
}

type bankSilentBracha struct{ dissy.Ports }

func (*bankSilentBracha) Activate(*dissy.Schedule) {}

func TestBankAnswersFreshReadsWhileFourthProposalIsWithheld(t *testing.T) {
	a, b := newBankSigner(t), newBankSigner(t)
	signed := a.pay(t, b.account, 10, 1)
	scheduler := dissy.NewFIFOScheduler()
	transport := dissy.NewInMemoryTransport()
	var first *dissy.Party
	for _, id := range []dissy.ID{"P1", "P2", "P3", "P4"} {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *bankApplication {
			application := &bankApplication{}
			if id == "P1" {
				application.initial = []bankInput{{"ingress", signed}}
				application.later = []bankInput{
					{"GetHeight", HeightRequest{RequestID: "stalled"}},
					{"GetBalance", BalanceRequest{RequestID: "balance", Height: 0, Account: a.account}},
				}
			}
			return application
		})
		library.Register[Bank]()
		library.Register[tob.FourBracha]("TOB")
		library.Register[bankPulse]("Pulse")
		if id == "P4" {
			library.Register[bankSilentBracha]("Bracha4")
		} else {
			library.Register[bracha.Bracha4]()
		}
		party := dissy.NewParty(id, library)
		party.SetTransport(transport)
		scheduler.Attach(party)
		if id == "P1" {
			first = party
		}
	}
	// Leave only the application pulse pending; honest network work reaches its
	// quiescent wait for the fourth proposal before issuing the test reads.
	for steps := 0; ; steps++ {
		if steps > 10000 {
			t.Fatal("ordering did not reach quiescence")
		}
		var chosen *dissy.Action
		for _, action := range scheduler.Actions() {
			if action.SID != "/base/pulse" {
				chosen = &action
				break
			}
		}
		if chosen == nil {
			break
		}
		if err := scheduler.Execute(*chosen); err != nil {
			t.Fatal(err)
		}
	}
	for _, sender := range []string{"P1", "P2", "P3"} {
		completed := false
		for _, event := range first.History(dissy.SID("/base/bank/order/Phase1" + sender)) {
			if event.Kind == dissy.EventOutput && event.MID == "msg" {
				completed = true
			}
		}
		if !completed {
			t.Fatalf("honest proposal from %s did not arrive", sender)
		}
	}
	bankStep(t, scheduler, "P1", "/base/pulse")
	bankIdle(t, scheduler)
	height, ok := first.NextAs[HeightReply]("GetHeight")
	if !ok || height.RequestID != "stalled" || height.Height != 0 {
		t.Fatalf("height while ordering stalled = %#v, %t", height, ok)
	}
	balance, ok := first.NextAs[BalanceReply]("GetBalance")
	if !ok || balance.RequestID != "balance" || balance.Balance.String() != "100" {
		t.Fatalf("balance while ordering stalled = %#v, %t", balance, ok)
	}
	for _, event := range first.History("/base/bank/order") {
		if event.Kind == dissy.EventOutput && event.From.SID == "/base/bank/order" && event.MID == "egress" {
			t.Fatal("TOB completed without the fourth proposal")
		}
	}
}

func timedPayment(signed payment.SignedPayment, phase uint64) tob.Transaction {
	item := tob.Payment(signed)
	item.TimeUTC = time.Date(2026, 10, 7, 12, 0, int(phase), 0, time.UTC)
	return item
}

func TestHeightMilestoneDoesNotWaitForFunding(t *testing.T) {
	a, b := newBankSigner(t), newBankSigner(t)
	const count = 400
	items := make([]tob.Transaction, count)
	for i := range items {
		items[i] = tob.Payment(a.pay(t, b.account, 150, i+1))
	}
	party, scheduler, bank, _ := scriptedBank([]bankInput{
		{"GetBalance", BalanceRequest{RequestID: "milestone", Height: count, Account: a.account}},
	}, [][]tob.Transaction{items})
	bankIdle(t, scheduler)
	if bank.state.Height != count || len(outstandingAt(t, &bank.state, a.account)) != count || len(bank.state.Transactions()) != 0 {
		t.Fatalf("height=%d, outstanding=%d, executed=%d", bank.state.Height, len(outstandingAt(t, &bank.state, a.account)), len(bank.state.Transactions()))
	}
	reply, ok := party.NextAs[BalanceReply]("GetBalance")
	if !ok || reply.Height != count || reply.Balance.String() != "100" {
		t.Fatalf("unfunded records blocked height read: %+v, %t", reply, ok)
	}
}

func TestRejectedOrDuplicateRecordCountsWithoutRewritingEarlierHeights(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		t.Run(fmt.Sprintf("invalid=%t", invalid), func(t *testing.T) {
			a, b, c := newBankSigner(t), newBankSigner(t), newBankSigner(t)
			waiting := a.pay(t, b.account, 150, 1)
			funding := c.pay(t, a.account, 100, 2)
			last := funding // Reconsidering an instruction must not execute it twice.
			if invalid {
				last.Signature = "00"
			}
			party, scheduler, bank, _ := scriptedBank([]bankInput{
				{"GetBalance", BalanceRequest{RequestID: "before", Height: 2, Account: a.account}},
				{"GetBalance", BalanceRequest{RequestID: "after", Height: 3, Account: a.account}},
			}, [][]tob.Transaction{{tob.Payment(waiting)}, {tob.Payment(funding)}, {timedPayment(last, 1)}})
			bankStep(t, scheduler, "P1", "/base")
			bankStep(t, scheduler, "P1", "/base/bank")
			for i := 0; i < 2; i++ {
				bankStep(t, scheduler, "P1", "/base/bank/order")
				bankStep(t, scheduler, "P1", "/base/bank")
			}
			bankStep(t, scheduler, "P1", "/base")
			early, ok := party.NextAs[BalanceReply]("GetBalance")
			if !ok || early.Height != 2 || early.Balance.String() != "50" {
				t.Fatalf("streaming first-pass read = %+v, %t", early, ok)
			}
			if len(outstandingAt(t, &bank.state, a.account)) != 0 || len(bank.state.Transactions()) != 2 {
				t.Fatal("funding did not immediately settle the older payment")
			}
			if _, ok := party.Next("GetBalance"); ok {
				t.Fatal("height three answered before its record")
			}
			bankStep(t, scheduler, "P1", "/base/bank/order")
			bankStep(t, scheduler, "P1", "/base/bank")
			bankStep(t, scheduler, "P1", "/base")
			late, ok := party.NextAs[BalanceReply]("GetBalance")
			if !ok || late.Height != 3 || late.Balance.String() != "50" {
				t.Fatalf("record changed settled balances: %+v, %t", late, ok)
			}
			assertStateBalance(t, &bank.state, 2, a.account, "50")
			if bank.state.Height != 3 || len(outstandingAt(t, &bank.state, a.account)) != 0 || len(bank.state.Transactions()) != 2 {
				t.Fatal("invalid or duplicate record changed execution")
			}
		})
	}
}

func unpackPayment(t *testing.T, signed payment.SignedPayment) payment.Transaction {
	t.Helper()
	var tx payment.Transaction
	if err := json.Unmarshal(signed.Payload, &tx); err != nil {
		t.Fatal(err)
	}
	return tx
}

func outstandingAt(t *testing.T, state *State, account string) []payment.Transaction {
	t.Helper()
	activity, ok := state.GetTransactionsAtHeight(state.Height, account)
	if !ok {
		t.Fatal("current activity unavailable")
	}
	result := make([]payment.Transaction, 0, len(activity.Outstanding))
	for _, record := range activity.Outstanding {
		result = append(result, record.Transaction)
	}
	return result
}

func TestTransactionReadsRetainTheirHeightAndDoNotBlockReadyReads(t *testing.T) {
	a, b, c := newBankSigner(t), newBankSigner(t), newBankSigner(t)
	waiting := a.pay(t, b.account, 150, 1)
	funding := c.pay(t, a.account, 100, 2)
	party, scheduler, machine, _ := scriptedBank([]bankInput{
		{"GetTransactions", TransactionsRequest{RequestID: "future", Height: 2, Account: a.account}},
		{"GetTransactions", TransactionsRequest{RequestID: "now", Height: 0, Account: a.account}},
		{"GetTransactions", TransactionsRequest{RequestID: "waiting", Height: 1, Account: a.account}},
	}, [][]tob.Transaction{{timedPayment(waiting, 1)}, {timedPayment(funding, 2)}})
	bankStep(t, scheduler, "P1", "/base")
	bankStep(t, scheduler, "P1", "/base/bank")
	bankStep(t, scheduler, "P1", "/base")
	now, ok := party.NextAs[TransactionsReply]("GetTransactions")
	if !ok || now.RequestID != "now" || len(now.Executed) != 0 || len(now.Outstanding) != 0 {
		t.Fatalf("initial activity=%+v", now)
	}
	for range 2 {
		bankStep(t, scheduler, "P1", "/base/bank/order")
		bankStep(t, scheduler, "P1", "/base/bank")
		bankStep(t, scheduler, "P1", "/base")
	}
	before, ok := party.NextAs[TransactionsReply]("GetTransactions")
	if !ok || before.RequestID != "waiting" || len(before.Outstanding) != 1 || len(before.Executed) != 0 {
		t.Fatalf("waiting activity=%+v", before)
	}
	after, ok := party.NextAs[TransactionsReply]("GetTransactions")
	if !ok || after.RequestID != "future" || len(after.Outstanding) != 0 || len(after.Executed) != 2 {
		t.Fatalf("settled activity=%+v", after)
	}
	if after.Executed[0].Transaction != unpackPayment(t, funding) || after.Executed[1].Transaction != unpackPayment(t, waiting) {
		t.Fatal("activity does not follow execution order")
	}
	if after.Executed[1].OrderedHeight != 1 || after.Executed[1].ExecutedHeight != 2 {
		t.Fatal("activity lost order/execution distinction")
	}
	historical, _ := machine.state.GetTransactionsAtHeight(1, a.account)
	if !reflect.DeepEqual(before.AccountTransactions, historical) {
		t.Fatal("historical activity changed after funding")
	}
	if len(machine.transactionReads) != 0 {
		t.Fatal("completed transaction reads retained")
	}
}
