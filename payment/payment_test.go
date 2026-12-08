package payment

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type testSigner struct {
	key     *ecdsa.PrivateKey
	encoded string
	address string
}

func newTestSigner(t *testing.T) testSigner {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encoded := hex.EncodeToString(elliptic.Marshal(key.Curve, key.X, key.Y))
	address, err := Address(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return testSigner{key, encoded, address}
}

func (signer testSigner) sign(t *testing.T, transaction Transaction) SignedPayment {
	t.Helper()
	return signer.signForNetwork(t, NetworkID, transaction)
}

func (signer testSigner) signForNetwork(t *testing.T, nid string, transaction Transaction) SignedPayment {
	t.Helper()
	message, err := SigningBytesForNetwork(nid, transaction)
	if err != nil {
		t.Fatal(err)
	}
	return signer.signBytes(t, message)
}

func (signer testSigner) signBytes(t *testing.T, message []byte) SignedPayment {
	t.Helper()
	digest := sha512.Sum384(message)
	r, s, err := ecdsa.Sign(rand.Reader, signer.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	encoded := make([]byte, 96)
	r.FillBytes(encoded[:48])
	s.FillBytes(encoded[48:])
	return SignedPayment{message, signer.encoded, hex.EncodeToString(encoded)}
}

func transfer(sender, receiver string, amount uint64, nonce int) Transaction {
	return Transaction{NID: NetworkID, Sender: sender, Receiver: receiver, Amount: amount, Nonce: fmt.Sprintf("%064x", nonce), ValidUntil: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func TestVerifyAuthenticatesOriginalJSONAndEveryField(t *testing.T) {
	alice, bob := newTestSigner(t), newTestSigner(t)
	tx := transfer(alice.address, bob.address, 10, 1)
	tx.Comment = "Coffee & cake <3 — ø 🙂"
	original := alice.sign(t, tx)
	verified, err := Verify(original)
	if err != nil || verified.Transaction() != tx {
		t.Fatalf("valid payment: %+v, %v", verified, err)
	}
	// Another serializer may use different whitespace, field order, or escapes.
	plain := strings.ReplaceAll(string(original.Payload), `\u0026`, "&")
	plain = strings.ReplaceAll(plain, `\u003c`, "<")
	plain = "\n " + plain + " \n"
	other := alice.signBytes(t, []byte(plain))
	decoded, err := Verify(other)
	if err != nil || decoded.Transaction() != tx {
		t.Fatalf("equivalent original JSON rejected: %v", err)
	}
	other.Payload = original.Payload // Same meaning is not the same signed bytes.
	if _, err := Verify(other); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("changed JSON spelling accepted: %v", err)
	}
	for name, change := range map[string]func(*Transaction){
		"network":  func(tx *Transaction) { tx.NID = "OTHER" },
		"sender":   func(tx *Transaction) { tx.Sender = bob.address },
		"receiver": func(tx *Transaction) { tx.Receiver = alice.address },
		"amount":   func(tx *Transaction) { tx.Amount++ },
		"nonce":    func(tx *Transaction) { tx.Nonce = fmt.Sprintf("%064x", 2) },
		"comment":  func(tx *Transaction) { tx.Comment += "!" },
		"deadline": func(tx *Transaction) { tx.ValidUntil = tx.ValidUntil.Add(time.Minute) },
	} {
		t.Run(name, func(t *testing.T) {
			changed := tx
			change(&changed)
			forged := original
			forged.Payload, _ = json.Marshal(changed)
			if _, err := Verify(forged); !errors.Is(err, ErrInvalidSignature) {
				t.Fatalf("edited %s accepted: %v", name, err)
			}
		})
	}
	for _, key := range []string{bob.encoded, "", "04" + strings.Repeat("0", 192)} {
		changed := original
		changed.PublicKey = key
		if _, err := Verify(changed); err == nil {
			t.Fatal("changed public key accepted")
		}
	}
	changed := original
	changed.Signature = strings.Repeat("0", 192)
	if _, err := Verify(changed); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("forged signature: %v", err)
	}
	changed.Signature = "00"
	if _, err := Verify(changed); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("short signature: %v", err)
	}
}

func TestAuthenticatedPayloadStillRequiresValidInstruction(t *testing.T) {
	alice, bob := newTestSigner(t), newTestSigner(t)
	tx := transfer(alice.address, bob.address, 10, 1)
	for name, change := range map[string]func(*Transaction){
		"wrong network":                func(tx *Transaction) { tx.NID = "OTHER" },
		"wrong owner":                  func(tx *Transaction) { tx.Sender = bob.address },
		"short address":                func(tx *Transaction) { tx.Receiver = "bad" },
		"uppercase address":            func(tx *Transaction) { tx.Receiver = strings.Repeat("A", 64) },
		"zero amount":                  func(tx *Transaction) { tx.Amount = 0 },
		"inexact amount":               func(tx *Transaction) { tx.Amount = MaxAmount + 1 },
		"short nonce":                  func(tx *Transaction) { tx.Nonce = "01" },
		"zero deadline":                func(tx *Transaction) { tx.ValidUntil = time.Time{} },
		"too many comment code points": func(tx *Transaction) { tx.Comment = strings.Repeat("🙂", 281) },
	} {
		t.Run(name, func(t *testing.T) {
			changed := tx
			change(&changed)
			payload, _ := json.Marshal(changed)
			if _, err := Verify(alice.signBytes(t, payload)); err == nil {
				t.Fatal("authenticated invalid instruction accepted")
			}
		})
	}
	tx.Comment = strings.Repeat("🙂", 280)
	if got, err := Verify(alice.sign(t, tx)); err != nil || got.Transaction() != tx {
		t.Fatalf("280 Unicode code points rejected: %v", err)
	}
	payload, _ := SigningBytes(tx)
	for _, bad := range []string{
		`null`, `[]`, string(payload) + `{}`,
		strings.Replace(string(payload), `"amount":10`, `"amount":10,"amount":20`, 1),
		strings.Replace(string(payload), `"amount":10`, `"Amount":10`, 1),
		strings.Replace(string(payload), `"amount":10`, `"amount":null`, 1),
		strings.Replace(string(payload), `"amount":10`, `"amount":10,"timeUTC":"2026-01-01T00:00:00Z"`, 1),
	} {
		if _, err := Verify(alice.signBytes(t, []byte(bad))); err == nil {
			t.Fatalf("invalid JSON instruction accepted: %s", bad)
		}
	}
}

func TestSignedDeadlineMustBePresentAndWellFormed(t *testing.T) {
	alice, bob := newTestSigner(t), newTestSigner(t)
	tx := transfer(alice.address, bob.address, 10, 1)
	payload, err := SigningBytes(tx)
	if err != nil {
		t.Fatal(err)
	}
	for name, replacement := range map[string]string{
		"missing":          "",
		"null":             `,"validUntil":null`,
		"invalid":          `,"validUntil":"tomorrow"`,
		"numeric":          `,"validUntil":1234`,
		"zero":             `,"validUntil":"0001-01-01T00:00:00Z"`,
		"UTC past range":   `,"validUntil":"0000-01-01T00:00:00+01:00"`,
		"UTC future range": `,"validUntil":"9999-12-31T23:59:59-01:00"`,
	} {
		t.Run(name, func(t *testing.T) {
			bad := strings.Replace(string(payload), `,"validUntil":"2099-01-01T00:00:00Z"`, replacement, 1)
			if _, err := Verify(alice.signBytes(t, []byte(bad))); !errors.Is(err, ErrInvalidTransaction) {
				t.Fatalf("authenticated %s deadline: %v", name, err)
			}
		})
	}
	tx.ValidUntil = time.Time{}
	if _, err := SigningBytes(tx); !errors.Is(err, ErrInvalidTransaction) {
		t.Fatalf("signed payment with no deadline: %v", err)
	}
	for _, text := range []string{"0000-01-01T00:00:00+01:00", "9999-12-31T23:59:59-01:00"} {
		// The input spelling is legal JSON, but normalizing it to UTC must not
		// create a year that a later receipt or actor Output cannot encode.
		tx.ValidUntil, err = time.Parse(time.RFC3339, text)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := SigningBytes(tx); !errors.Is(err, ErrInvalidTransaction) {
			t.Fatalf("signed deadline outside UTC JSON range: %v", err)
		}
	}
}

func TestDeadlineNormalizationAndVerificationWithoutAClock(t *testing.T) {
	alice, bob := newTestSigner(t), newTestSigner(t)
	tx := transfer(alice.address, bob.address, 10, 1)
	original := alice.sign(t, tx)
	otherJSON := strings.Replace(string(original.Payload), `2099-01-01T00:00:00Z`, `2099-01-01T01:00:00.000+01:00`, 1)
	other, err := Verify(alice.signBytes(t, []byte(otherJSON)))
	if err != nil || other.Transaction() != tx {
		t.Fatalf("equivalent signed deadlines differ: %+v, %v", other.Transaction(), err)
	}
	// Authentication never consults a wall clock. The ordered ledger decides
	// whether this otherwise valid payment has expired.
	tx.ValidUntil = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if verified, err := Verify(alice.sign(t, tx)); err != nil || verified.Transaction() != tx {
		t.Fatalf("past deadline failed authentication: %+v, %v", verified, err)
	}
}

func TestExplicitNetworkAndSenderOwnership(t *testing.T) {
	alice, bob := newTestSigner(t), newTestSigner(t)
	tx := transfer(alice.address, bob.address, 17, 1)
	tx.NID = "CSAUMAIN"
	signed := alice.signForNetwork(t, "CSAUMAIN", tx)
	verified, err := VerifyForNetwork("CSAUMAIN", signed)
	if err != nil || verified.Transaction() != tx {
		t.Fatalf("replicated network rejected: %v", err)
	}
	if _, err := Verify(signed); !errors.Is(err, ErrNetwork) {
		t.Fatalf("dummy accepted another network: %v", err)
	}
	if _, err := NewLedger().Apply(verified); !errors.Is(err, ErrNetwork) {
		t.Fatalf("dummy applied another network: %v", err)
	}
	raw, _ := hex.DecodeString(alice.encoded)
	digest := sha256.Sum256(raw)
	if alice.address != hex.EncodeToString(digest[:]) {
		t.Fatal("address does not hash the raw public key")
	}
}
