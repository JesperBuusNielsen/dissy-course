package wallet

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/JesperBuusNielsen/dissy-course/payment"
)

func TestExpiredPaymentSubmissionAndAuthorizedHistory(t *testing.T) {
	sender, receiver := newWalletSigner(t), newWalletSigner(t)
	signed := sender.pay(t, receiver.address, 10, 1)
	var tx payment.Transaction
	if err := json.Unmarshal(signed.Payload, &tx); err != nil {
		t.Fatal(err)
	}
	tx.ValidUntil = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	payload, err := payment.SigningBytes(tx)
	if err != nil {
		t.Fatal(err)
	}
	signed = sender.signBytes(t, payload)
	handler := Handler(NewDummy(), "")
	for range 2 {
		// Even an already expired payment only receives a submission ack.
		// Its ledger status requires a separately authorized account read.
		requireSubmission(t, httpJSON(t, handler, http.MethodPost, "/api/payments", signed), tx)
	}
	for _, owner := range []walletSigner{sender, receiver} {
		var activity payment.TransactionsView
		requireJSON(t, httpJSON(t, handler, http.MethodPost, "/api/transactions", owner.read(t, payment.ReadTransactions, 1)), http.StatusOK, &activity)
		if len(activity.Executed) != 0 || len(activity.Outstanding) != 0 {
			t.Fatalf("expired history: %+v", activity)
		}
		if owner.address == sender.address {
			if len(activity.TimedOut) != 1 || activity.TimedOut[0].Transaction != tx ||
				activity.TimedOut[0].TimedOutHeight != 1 || activity.TimedOut[0].TimedOutTimeUTC != activity.TimeUTC {
				t.Fatalf("missing sender timeout: %+v", activity)
			}
		} else if len(activity.TimedOut) != 0 {
			t.Fatalf("receiver saw an incoming payment which never executed: %+v", activity)
		}
		var balance payment.BalanceView
		requireJSON(t, httpJSON(t, handler, http.MethodPost, "/api/balance", owner.read(t, payment.ReadBalance, 1)), http.StatusOK, &balance)
		if balance.Balance != "100" {
			t.Fatalf("expired payment changed balance: %+v", balance)
		}
	}
	var before payment.TransactionsView
	requireJSON(t, httpJSON(t, handler, http.MethodPost, "/api/transactions", sender.read(t, payment.ReadTransactions, 0)), http.StatusOK, &before)
	if len(before.TimedOut) != 0 {
		t.Fatalf("future timeout leaked into old snapshot: %+v", before)
	}
}
