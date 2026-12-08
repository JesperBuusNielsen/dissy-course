package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/wallet"
)

// This opt-in demonstration sends a real toy payment to the group's running
// reader, using two fresh accounts. Operators choose which replicas to stop.
func TestBank7WalletHTTP(t *testing.T) {
	baseURL := strings.TrimRight(os.Getenv("DISSY_BANK7_TEST_URL"), "/")
	nid := os.Getenv("DISSY_BANK7_TEST_NID")
	if baseURL == "" && nid == "" {
		t.Skip("set DISSY_BANK7_TEST_URL and DISSY_BANK7_TEST_NID for a running project bank")
	}
	if baseURL == "" || nid == "" {
		t.Fatal("set both the URL and project network ID")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	call := func(path string, body any, status int, reply any) {
		t.Helper()
		method := http.MethodGet
		var data []byte
		var err error
		if body != nil {
			method = http.MethodPost
			data, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, baseURL+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			reason, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
			t.Fatalf("%s returned %d: %s", path, resp.StatusCode, reason)
		}
		if err := json.NewDecoder(resp.Body).Decode(reply); err != nil {
			t.Fatal(err)
		}
	}
	var network wallet.NetworkInfo
	call("/api/network", nil, http.StatusOK, &network)
	if network.NID != nid || network.ReaderID == "" {
		t.Fatalf("selected endpoint belongs to %+v, expected group %q and its reader", network, nid)
	}

	sender, receiver := newDemoAccount(t), newDemoAccount(t)
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	tx := payment.Transaction{NID: nid, Sender: sender.address, Receiver: receiver.address, Amount: 1,
		Nonce: hex.EncodeToString(nonce[:]), Comment: "Bank7 acceptance", ValidUntil: time.Now().UTC().Add(5 * time.Minute)}
	payload, err := payment.SigningBytesForNetwork(nid, tx)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha512.Sum384(payload)
	r, s, err := ecdsa.Sign(rand.Reader, sender.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	var sig [96]byte
	r.FillBytes(sig[:48])
	s.FillBytes(sig[48:])
	signed := payment.SignedPayment{PublicKey: sender.public, Payload: payload, Signature: hex.EncodeToString(sig[:])}

	// Ask at the next height. Honest replicas retain the request if they have
	// not reached it. Other wallets can also advance the ledger, so continue
	// until our own payment appears at a common height.
	var head payment.Head
	call("/api/head?nid="+url.QueryEscape(nid), nil, http.StatusOK, &head)
	var submission wallet.Submission
	call("/api/payments", signed, http.StatusAccepted, &submission)
	if submission.Status != "queued" {
		t.Fatalf("submission status %q", submission.Status)
	}
	// Retry the original signed bytes, as a wallet uncertain of delivery does.
	call("/api/payments", signed, http.StatusAccepted, &submission)
	for h := head.Height + 1; ; h++ {
		claim := func(account demoAccount, operation string) payment.SignedRead {
			t.Helper()
			read, err := payment.SignRead(account.key, payment.ReadClaim{NID: nid, ReaderID: network.ReaderID,
				Account: account.address, Height: h, Operation: operation, RequestID: fmt.Sprintf("demo-%s-%d", operation, h)})
			if err != nil {
				t.Fatal(err)
			}
			return read
		}
		var activity payment.TransactionsView
		call("/api/transactions", claim(sender, payment.ReadTransactions), http.StatusOK, &activity)
		if len(activity.TimedOut) != 0 {
			t.Fatal("payment timed out before execution")
		}
		if len(activity.Executed) == 0 {
			continue
		}
		if len(activity.Executed) != 1 || activity.Executed[0].Transaction.Nonce != tx.Nonce ||
			activity.Height != h || activity.NID != nid || activity.Address != sender.address {
			t.Fatalf("unexpected execution history at height %d: %+v", h, activity)
		}
		for _, expected := range []struct {
			account demoAccount
			balance string
		}{{sender, "99"}, {receiver, "101"}} {
			var balance payment.BalanceView
			call("/api/balance", claim(expected.account, payment.ReadBalance), http.StatusOK, &balance)
			if balance.Balance != expected.balance || balance.Height != h || balance.NID != nid || balance.Address != expected.account.address {
				t.Fatalf("balance at height %d: %+v, want %s", h, balance, expected.balance)
			}
		}
		t.Logf("reader %s on %s confirmed one execution and balances 99/101 at height %d", network.ReaderID, nid, h)
		return
	}
}

type demoAccount struct {
	key     *ecdsa.PrivateKey
	public  string
	address string
}

func newDemoAccount(t *testing.T) demoAccount {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	public := hex.EncodeToString(encoded)
	address, err := payment.Address(public)
	if err != nil {
		t.Fatal(err)
	}
	return demoAccount{key, public, address}
}
