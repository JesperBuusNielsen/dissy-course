package wallet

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
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JesperBuusNielsen/dissy-course/payment"
)

type walletSigner struct {
	key     *ecdsa.PrivateKey
	encoded string
	address string
}

func newWalletSigner(t *testing.T) walletSigner {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encoded := hex.EncodeToString(elliptic.Marshal(key.Curve, key.X, key.Y))
	address, err := payment.Address(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return walletSigner{key, encoded, address}
}

func (signer walletSigner) signBytes(t *testing.T, payload []byte) payment.SignedPayment {
	t.Helper()
	digest := sha512.Sum384(payload)
	r, s, err := ecdsa.Sign(rand.Reader, signer.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	signature := make([]byte, 96)
	r.FillBytes(signature[:48])
	s.FillBytes(signature[48:])
	return payment.SignedPayment{Payload: payload, PublicKey: signer.encoded, Signature: hex.EncodeToString(signature)}
}

func (signer walletSigner) pay(t *testing.T, receiver string, amount uint64, nonce int) payment.SignedPayment {
	t.Helper()
	tx := payment.Transaction{
		NID: payment.NetworkID, Sender: signer.address, Receiver: receiver,
		Amount: amount, Nonce: fmt.Sprintf("%064x", nonce),
		Comment:    "Coffee & cake <3 — ø 🙂",
		ValidUntil: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	payload, err := payment.SigningBytes(tx)
	if err != nil {
		t.Fatal(err)
	}
	return signer.signBytes(t, payload)
}

func (signer walletSigner) read(t *testing.T, operation string, height uint64) payment.SignedRead {
	t.Helper()
	claim := payment.ReadClaim{
		NID: payment.NetworkID, Account: signer.address, ReaderID: "dummy",
		RequestID: fmt.Sprintf("%s-%d", operation, height), Operation: operation, Height: height,
	}
	signed, err := payment.SignRead(signer.key, claim)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func httpJSON(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Origin", "https://wallet.example")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func requireJSON(t *testing.T, response *httptest.ResponseRecorder, status int, result any) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("HTTP status %d, wanted %d: %s", response.Code, status, response.Body.String())
	}
	if err := json.Unmarshal(response.Body.Bytes(), result); err != nil {
		t.Fatalf("invalid JSON response %s: %v", response.Body.String(), err)
	}
}

func requireSubmission(t *testing.T, response *httptest.ResponseRecorder, tx payment.Transaction) {
	t.Helper()
	var submission Submission
	requireJSON(t, response, http.StatusAccepted, &submission)
	if submission.Status != "queued" || submission.Transaction != tx {
		t.Fatalf("submission = %+v", submission)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &fields); err != nil || len(fields) != 2 || fields["transaction"] == nil || fields["status"] == nil {
		t.Fatalf("submission leaked ledger data: %s, %v", response.Body.String(), err)
	}
}

func TestWalletAndCrossOriginEdge(t *testing.T) {
	handler := Handler(NewDummy(), "")
	owner := newWalletSigner(t)
	response := httpJSON(t, handler, http.MethodPost, "/api/balance", owner.read(t, payment.ReadBalance, 0))
	var balance payment.BalanceView
	requireJSON(t, response, http.StatusOK, &balance)
	if balance.Balance != "100" || balance.Address != owner.address || balance.Height != 0 || response.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("balance = %+v, headers %v", balance, response.Header())
	}
	var network NetworkInfo
	requireJSON(t, httpJSON(t, handler, http.MethodGet, "/api/network", nil), http.StatusOK, &network)
	if network.NID != payment.NetworkID || network.ReaderID != "dummy" {
		t.Fatalf("network = %+v", network)
	}
	request := httptest.NewRequest(http.MethodOptions, "/api/balance", nil)
	request.Header.Set("Origin", "https://another-wallet.example")
	request.Header.Set("Access-Control-Request-Method", "POST")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || response.Header().Get("Access-Control-Allow-Headers") != "Content-Type" {
		t.Fatalf("preflight = %d %v", response.Code, response.Header())
	}
	for _, path := range []string{"/", "/app.js", "/style.css", "/config.json"} {
		response = httpJSON(t, handler, http.MethodGet, path, nil)
		if response.Code != http.StatusOK || response.Body.Len() == 0 {
			t.Errorf("asset %s: status %d, bytes %d", path, response.Code, response.Body.Len())
		}
	}
}

func TestEdgeRejectsMalformedRequests(t *testing.T) {
	handler := Handler(NewDummy(), "")
	for _, body := range []string{"{}", "not JSON", "{} {}", `{"extra":true}`, strings.Repeat("x", 9000)} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/payments", strings.NewReader(body)))
		var message map[string]string
		requireJSON(t, response, http.StatusBadRequest, &message)
		if message["error"] == "" {
			t.Fatalf("error response has no explanation: %s", response.Body.String())
		}
	}
	response := httpJSON(t, handler, http.MethodGet, "/api/head?nid=OTHER", nil)
	if response.Code != http.StatusBadRequest {
		t.Fatal("unsupported network accepted")
	}
}

func TestWebCryptoPaymentOverHTTP(t *testing.T) {
	// Public fixtures signed by WebCrypto exercise original JSON bytes and raw
	// r || s encoding. Possessing one is permission to submit, never to read.
	for _, fixture := range []string{"webcrypto-payment.json", "webcrypto-comment.json"} {
		t.Run(fixture, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join("testdata", fixture))
			if err != nil {
				t.Fatal(err)
			}
			var signed payment.SignedPayment
			if err := json.Unmarshal(body, &signed); err != nil {
				t.Fatal(err)
			}
			verified, err := payment.Verify(signed)
			if err != nil {
				t.Fatal(err)
			}
			handler := Handler(NewDummy(), "")
			var first string
			for attempt := range 2 {
				response := httpJSON(t, handler, http.MethodPost, "/api/payments", signed)
				requireSubmission(t, response, verified.Transaction())
				if attempt == 0 {
					first = response.Body.String()
				} else if response.Body.String() != first {
					t.Fatal("retry changed submission acknowledgement")
				}
			}
			var head payment.Head
			requireJSON(t, httpJSON(t, handler, http.MethodGet, "/api/head?nid=CSAUDUMB", nil), http.StatusOK, &head)
			if head.Height != 1 {
				t.Fatalf("dummy retry ordered twice: %+v", head)
			}
		})
	}
}

func TestStaticExportUsesSameApp(t *testing.T) {
	directory := t.TempDir()
	if err := Export(directory, "https://edge.example"); err != nil {
		t.Fatal(err)
	}
	handler := Handler(NewDummy(), "https://edge.example")
	for _, name := range []string{"index.html", "app.js", "style.css"} {
		path := "/" + name
		if name == "index.html" {
			path = "/"
		}
		response := httpJSON(t, handler, http.MethodGet, path, nil)
		want, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(response.Body)
		if string(got) != string(want) {
			t.Errorf("exported %s differs from locally served asset", name)
		}
	}
	config, err := os.ReadFile(filepath.Join(directory, "config.json"))
	if err != nil || string(config) != `{"edgeURL":"https://edge.example"}` {
		t.Fatalf("config = %s, err = %v", config, err)
	}
	if err := Export(t.TempDir(), "http://edge.example"); err == nil {
		t.Fatal("insecure deployed edge accepted")
	}
}

func TestCommentPayloadAndAuthorizedHeightIndexedHTTPViews(t *testing.T) {
	alice, bob := newWalletSigner(t), newWalletSigner(t)
	signed := alice.pay(t, bob.address, 7, 1)
	verified, err := payment.Verify(signed)
	if err != nil {
		t.Fatal(err)
	}
	tx := verified.Transaction()
	handler := Handler(NewDummy(), "")
	var before payment.Head
	requireJSON(t, httpJSON(t, handler, http.MethodGet, "/api/head?nid=CSAUDUMB", nil), http.StatusOK, &before)
	if before.Height != 0 || !before.TimeUTC.IsZero() {
		t.Fatalf("fresh head: %+v", before)
	}
	requireSubmission(t, httpJSON(t, handler, http.MethodPost, "/api/payments", signed), tx)
	var head payment.Head
	requireJSON(t, httpJSON(t, handler, http.MethodGet, "/api/head?nid=CSAUDUMB", nil), http.StatusOK, &head)
	if head.Height != 1 || head.TimeUTC.IsZero() {
		t.Fatalf("ordered head: %+v", head)
	}
	for _, owner := range []walletSigner{alice, bob} {
		var past payment.TransactionsView
		requireJSON(t, httpJSON(t, handler, http.MethodPost, "/api/transactions", owner.read(t, payment.ReadTransactions, 0)), http.StatusOK, &past)
		if past.Height != 0 || len(past.Executed) != 0 || len(past.Outstanding) != 0 || len(past.TimedOut) != 0 {
			t.Fatalf("past history leaked payment: %+v", past)
		}
		var current payment.TransactionsView
		requireJSON(t, httpJSON(t, handler, http.MethodPost, "/api/transactions", owner.read(t, payment.ReadTransactions, 1)), http.StatusOK, &current)
		if current.Head != head || len(current.Executed) != 1 || current.Executed[0].Transaction != tx || current.Executed[0].TimeUTC != head.TimeUTC {
			t.Fatalf("activity lost signed comment or height: %+v", current)
		}
		var balance payment.BalanceView
		requireJSON(t, httpJSON(t, handler, http.MethodPost, "/api/balance", owner.read(t, payment.ReadBalance, 0)), http.StatusOK, &balance)
		if balance.Balance != "100" || balance.Height != 0 {
			t.Fatalf("past balance changed: %+v", balance)
		}
		response := httpJSON(t, handler, http.MethodPost, "/api/balance", owner.read(t, payment.ReadBalance, 2))
		if response.Code != http.StatusConflict {
			t.Fatalf("dummy future height = %d, want 409", response.Code)
		}
	}
	var idle payment.Head
	requireJSON(t, httpJSON(t, handler, http.MethodGet, "/api/head?nid=CSAUDUMB", nil), http.StatusOK, &idle)
	if idle != head {
		t.Fatal("refresh advanced ledger time")
	}
}

func TestAccountReadsRequireExactOwnerAuthorization(t *testing.T) {
	alice, mallory := newWalletSigner(t), newWalletSigner(t)
	handler := Handler(NewDummy(), "")
	for _, path := range []string{"balance", "transactions"} {
		response := httpJSON(t, handler, http.MethodGet, "/api/"+path+"?nid=CSAUDUMB&address="+alice.address+"&height=0", nil)
		if response.Code < 400 {
			t.Fatalf("unauthenticated legacy %s read succeeded: %s", path, response.Body.String())
		}
		response = httpJSON(t, handler, http.MethodPost, "/api/"+path, payment.SignedRead{})
		if response.Code != http.StatusForbidden {
			t.Fatalf("unsigned %s read = %d", path, response.Code)
		}
	}
	authorized := alice.read(t, payment.ReadBalance, 0)
	for name, change := range map[string]func(payment.ReadClaim) payment.ReadClaim{
		"reader":    func(c payment.ReadClaim) payment.ReadClaim { c.ReaderID = "AnotherReader"; return c },
		"network":   func(c payment.ReadClaim) payment.ReadClaim { c.NID = "CSAUMAIN"; return c },
		"operation": func(c payment.ReadClaim) payment.ReadClaim { c.Operation = payment.ReadTransactions; return c },
	} {
		t.Run(name, func(t *testing.T) {
			var claim payment.ReadClaim
			if err := json.Unmarshal(authorized.Payload, &claim); err != nil {
				t.Fatal(err)
			}
			claim = change(claim)
			signed, err := payment.SignRead(alice.key, claim)
			if err != nil {
				t.Fatal(err)
			}
			response := httpJSON(t, handler, http.MethodPost, "/api/balance", signed)
			if response.Code != http.StatusForbidden {
				t.Fatalf("wrong %s accepted: %d %s", name, response.Code, response.Body.String())
			}
		})
	}
	for name, signed := range map[string]payment.SignedRead{
		"wrong owner": func() payment.SignedRead {
			forged := mallory.signBytes(t, authorized.Payload)
			return payment.SignedRead{Payload: forged.Payload, PublicKey: forged.PublicKey, Signature: forged.Signature}
		}(),
		"altered height": func() payment.SignedRead {
			changed := authorized
			changed.Payload = bytes.ReplaceAll(authorized.Payload, []byte(`"height":0`), []byte(`"height":1`))
			return changed
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			response := httpJSON(t, handler, http.MethodPost, "/api/balance", signed)
			if response.Code != http.StatusForbidden {
				t.Fatalf("%s accepted: %d %s", name, response.Code, response.Body.String())
			}
		})
	}
	// Unsigned URL parameters cannot redirect an otherwise valid authorization.
	var balance payment.BalanceView
	requireJSON(t, httpJSON(t, handler, http.MethodPost, "/api/balance?height=99&address="+mallory.address, authorized), http.StatusOK, &balance)
	if balance.Height != 0 || balance.Address != alice.address {
		t.Fatalf("unsigned parameters changed authorization: %+v", balance)
	}
}

func TestReplayedPaymentDoesNotDiscloseFreshBalances(t *testing.T) {
	alice, bob := newWalletSigner(t), newWalletSigner(t)
	handler := Handler(NewDummy(), "")
	payment1 := alice.pay(t, bob.address, 10, 1)
	verified, err := payment.Verify(payment1)
	if err != nil {
		t.Fatal(err)
	}
	first := httpJSON(t, handler, http.MethodPost, "/api/payments", payment1)
	requireSubmission(t, first, verified.Transaction())
	second := bob.pay(t, alice.address, 7, 2)
	secondVerified, err := payment.Verify(second)
	if err != nil {
		t.Fatal(err)
	}
	requireSubmission(t, httpJSON(t, handler, http.MethodPost, "/api/payments", second), secondVerified.Transaction())
	replayed := httpJSON(t, handler, http.MethodPost, "/api/payments", payment1)
	requireSubmission(t, replayed, verified.Transaction())
	if replayed.Body.String() != first.Body.String() {
		t.Fatalf("old signed payment disclosed new ledger state: first=%s, replay=%s", first.Body.String(), replayed.Body.String())
	}
	var balance payment.BalanceView
	requireJSON(t, httpJSON(t, handler, http.MethodPost, "/api/balance", alice.read(t, payment.ReadBalance, 2)), http.StatusOK, &balance)
	if balance.Balance != "97" {
		t.Fatalf("signed account read = %+v", balance)
	}
	var head payment.Head
	requireJSON(t, httpJSON(t, handler, http.MethodGet, "/api/head?nid=CSAUDUMB", nil), http.StatusOK, &head)
	if head.Height != 2 {
		t.Fatalf("dummy replay created another ordered record: %+v", head)
	}
}

func TestDummyBackendEnforcesReadOperationWithoutHTTP(t *testing.T) {
	owner := newWalletSigner(t)
	var backend Backend = NewDummy()
	if _, err := backend.Transactions(context.Background(), owner.read(t, payment.ReadBalance, 0)); err == nil {
		t.Fatalf("balance permission authorized transaction list: %v", err)
	}
	if _, err := backend.Balance(context.Background(), owner.read(t, payment.ReadTransactions, 0)); err == nil {
		t.Fatalf("transaction permission authorized balance: %v", err)
	}
}
