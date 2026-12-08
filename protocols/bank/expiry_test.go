package bank

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/tob"
)

func TestBankTimeoutHistoryIsIndependentOfActivationGrouping(t *testing.T) {
	alice, bob, donor := newBankSigner(t), newBankSigner(t), newBankSigner(t)
	start := time.Date(2026, 10, 12, 10, 0, 0, 0, time.UTC)
	waiting := payUntil(t, alice, bob.account, 150, 1, start.Add(time.Minute))
	funding := donor.pay(t, alice.account, 100, 2)
	stream := []tob.Transaction{tob.Payment(waiting), tob.Payment(funding)}
	stream[0].TimeUTC, stream[1].TimeUTC = start, start.Add(2*time.Minute)
	initial := []bankInput{
		{"GetTransactions", TransactionsRequest{RequestID: "after", Height: 2, Account: alice.account}},
		{"GetTransactions", TransactionsRequest{RequestID: "before", Height: 1, Account: alice.account}},
		{"GetBalance", BalanceRequest{RequestID: "balance", Height: 2, Account: alice.account}},
	}
	var previous map[string]TransactionsReply
	for _, grouped := range []bool{false, true} {
		t.Run(fmt.Sprintf("grouped=%t", grouped), func(t *testing.T) {
			chunks := [][]tob.Transaction{stream}
			if !grouped {
				chunks = [][]tob.Transaction{{stream[0]}, {stream[1]}}
			}
			party, scheduler, bank, _ := scriptedBank(initial, chunks)
			bankStep(t, scheduler, "P1", "/base")
			bankStep(t, scheduler, "P1", "/base/bank")
			for range chunks {
				bankStep(t, scheduler, "P1", "/base/bank/order")
				bankStep(t, scheduler, "P1", "/base/bank")
			}
			bankIdle(t, scheduler)
			replies := make(map[string]TransactionsReply)
			for reply, ok := party.NextAs[TransactionsReply]("GetTransactions"); ok; reply, ok = party.NextAs[TransactionsReply]("GetTransactions") {
				if _, duplicate := replies[reply.RequestID]; duplicate {
					t.Fatalf("duplicate read response %s", reply.RequestID)
				}
				replies[reply.RequestID] = reply
			}
			before, after := replies["before"], replies["after"]
			if len(replies) != 2 || before.Height != 1 || before.TimeUTC != start ||
				len(before.Outstanding) != 1 || len(before.TimedOut) != 0 || len(before.Executed) != 0 ||
				before.Outstanding[0].TimedOutHeight != 0 || !before.Outstanding[0].TimedOutTimeUTC.IsZero() {
				t.Fatalf("historical read leaked future timeout: %+v", before)
			}
			if after.Height != 2 || after.TimeUTC != stream[1].TimeUTC ||
				len(after.Executed) != 1 || len(after.Outstanding) != 0 || len(after.TimedOut) != 1 ||
				after.Executed[0].Transaction != unpackPayment(t, funding) {
				t.Fatalf("timeout read: %+v", after)
			}
			expired := after.TimedOut[0]
			if expired.Transaction != unpackPayment(t, waiting) || expired.OrderedHeight != 1 ||
				expired.TimedOutHeight != 2 || expired.TimedOutTimeUTC != stream[1].TimeUTC || expired.ExecutedHeight != 0 {
				t.Fatalf("timeout metadata: %+v", expired)
			}
			balance, ok := party.NextAs[BalanceReply]("GetBalance")
			if !ok || balance.Height != 2 || balance.Balance.String() != "200" {
				t.Fatalf("funding revived expired payment: %+v, %v", balance, ok)
			}
			assertStateBalance(t, &bank.state, 2, bob.account, "100")
			assertTransactions(t, bank.state.Transactions(), []payment.Transaction{unpackPayment(t, funding)})
			if previous != nil && !reflect.DeepEqual(previous, replies) {
				t.Fatalf("grouping changed height-selected replies: separate=%+v grouped=%+v", previous, replies)
			}
			previous = replies
		})
	}
}

func payUntil(t *testing.T, signer bankSigner, to string, amount uint64, nonce int, until time.Time) payment.SignedPayment {
	t.Helper()
	signed := signer.pay(t, to, amount, nonce)
	transaction := unpackPayment(t, signed)
	transaction.ValidUntil = until
	payload, err := payment.SigningBytesForNetwork(NetworkID, transaction)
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
	signed.Payload, signed.Signature = payload, hex.EncodeToString(signature)
	return signed
}
