package payment

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func readClaim(account string) ReadClaim {
	return ReadClaim{
		NID: "CSAUMAIN", Account: account, ReaderID: "Reader1",
		RequestID: "read-1", Operation: ReadBalance, Height: 42,
	}
}

func signReadBytes(t *testing.T, signer testSigner, payload []byte) SignedRead {
	t.Helper()
	signed := signer.signBytes(t, payload)
	return SignedRead{Payload: signed.Payload, PublicKey: signed.PublicKey, Signature: signed.Signature}
}

func TestReadAuthorizationAuthenticatesOriginalBytesAndAllFields(t *testing.T) {
	owner, other := newTestSigner(t), newTestSigner(t)
	claim := readClaim(owner.address)
	signed, err := SignRead(owner.key, claim)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := VerifyReadForNetwork(claim.NID, claim.ReaderID, signed); err != nil || got != claim {
		t.Fatalf("valid read = %+v, %v", got, err)
	}
	for name, change := range map[string]func(*ReadClaim){
		"network":   func(c *ReadClaim) { c.NID = "CSAUDUMB" },
		"account":   func(c *ReadClaim) { c.Account = other.address },
		"reader":    func(c *ReadClaim) { c.ReaderID = "Reader2" },
		"request":   func(c *ReadClaim) { c.RequestID += "-other" },
		"operation": func(c *ReadClaim) { c.Operation = ReadTransactions },
		"height":    func(c *ReadClaim) { c.Height++ },
	} {
		t.Run(name, func(t *testing.T) {
			altered := claim
			change(&altered)
			forged := signed
			forged.Payload, _ = json.Marshal(altered)
			if _, err := VerifyReadForNetwork(claim.NID, claim.ReaderID, forged); !errors.Is(err, ErrInvalidSignature) {
				t.Fatalf("changed %s accepted: %v", name, err)
			}
		})
	}
	// Field order and whitespace are allowed, but only their signed spelling is
	// accepted. No verifier constructs replacement signing bytes from the claim.
	original := []byte(` { "height":42,"operation":"balance","requestID":"read-1","readerID":"Reader1","account":"` + owner.address + `","nid":"CSAUMAIN" } `)
	alternative := signReadBytes(t, owner, original)
	if got, err := VerifyReadForNetwork(claim.NID, claim.ReaderID, alternative); err != nil || got != claim {
		t.Fatalf("alternative JSON = %+v, %v", got, err)
	}
	alternative.Payload = signed.Payload
	if _, err := VerifyReadForNetwork(claim.NID, claim.ReaderID, alternative); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("re-encoded signed JSON accepted: %v", err)
	}
}

func TestReadAuthorizationBindsOwnerReaderAndNetwork(t *testing.T) {
	owner, other := newTestSigner(t), newTestSigner(t)
	claim := readClaim(owner.address)
	signed, err := SignRead(owner.key, claim)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyReadForNetwork(claim.NID, "Reader2", signed); !errors.Is(err, ErrReaderMismatch) {
		t.Fatalf("another registered reader reused authorization: %v", err)
	}
	if _, err := VerifyReadForNetwork("CSAUDUMB", claim.ReaderID, signed); !errors.Is(err, ErrNetwork) {
		t.Fatalf("another bank reused authorization: %v", err)
	}
	// The other account holder can make a valid signature but cannot grant
	// permission for the original owner's account.
	forged := signReadBytes(t, other, signed.Payload)
	if _, err := VerifyReadForNetwork(claim.NID, claim.ReaderID, forged); !errors.Is(err, ErrAccountMismatch) {
		t.Fatalf("another key authorized the account: %v", err)
	}
	if _, err := SignRead(other.key, claim); !errors.Is(err, ErrAccountMismatch) {
		t.Fatalf("client helper signed another owner's claim: %v", err)
	}
	for _, key := range []string{"", strings.Repeat("0", 194), other.encoded} {
		changed := signed
		changed.PublicKey = key
		if _, err := VerifyReadForNetwork(claim.NID, claim.ReaderID, changed); err == nil {
			t.Fatalf("substituted key accepted: %s", key)
		}
	}
	for _, signature := range []string{"", "00", strings.Repeat("0", 192), strings.Repeat("F", 192)} {
		changed := signed
		changed.Signature = signature
		if _, err := VerifyReadForNetwork(claim.NID, claim.ReaderID, changed); !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("invalid signature accepted: %v", err)
		}
	}
}

func TestReadAuthorizationRequiresOneExplicitUnambiguousClaim(t *testing.T) {
	owner := newTestSigner(t)
	claim := readClaim(owner.address)
	signed, err := SignRead(owner.key, claim)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(signed.Payload, &fields); err != nil {
		t.Fatal(err)
	}
	for name := range fields {
		t.Run(name, func(t *testing.T) {
			for _, omit := range []bool{false, true} {
				changed := make(map[string]json.RawMessage)
				for key, value := range fields {
					changed[key] = value
				}
				if omit {
					delete(changed, name)
				} else {
					changed[name] = json.RawMessage("null")
				}
				payload, _ := json.Marshal(changed)
				if _, err := VerifyReadForNetwork(claim.NID, claim.ReaderID, signReadBytes(t, owner, payload)); !errors.Is(err, ErrInvalidRead) {
					t.Fatalf("omit=%v: accepted malformed %s: %v", omit, name, err)
				}
			}
		})
	}
	for _, malformed := range []string{
		`null`, `[]`, string(signed.Payload) + `{}`,
		strings.Replace(string(signed.Payload), `"height":42`, `"height":42,"height":43`, 1),
		strings.Replace(string(signed.Payload), `"height":42`, `"height":42,"heig\u0068t":43`, 1),
		strings.Replace(string(signed.Payload), `"height":42`, `"Height":42`, 1),
		strings.Replace(string(signed.Payload), `"height":42`, `"height":-1`, 1),
		strings.Replace(string(signed.Payload), `"height":42`, `"height":4.2`, 1),
		strings.Replace(string(signed.Payload), `"height":42`, `"height":"42"`, 1),
		strings.Replace(string(signed.Payload), `"height":42`, `"height":42,"sender":"`+owner.address+`"`, 1),
		strings.Replace(string(signed.Payload), `"balance"`, `"all-accounts"`, 1),
		strings.Replace(string(signed.Payload), `"read-1"`, `"  "`, 1),
		strings.Replace(string(signed.Payload), `"read-1"`, "\"read-\xff\"", 1),
	} {
		if _, err := VerifyReadForNetwork(claim.NID, claim.ReaderID, signReadBytes(t, owner, []byte(malformed))); !errors.Is(err, ErrInvalidRead) {
			t.Fatalf("accepted malformed authorization %s: %v", malformed, err)
		}
	}
}

func TestReadAuthorizationHasNoFreshnessOrHeightPolicy(t *testing.T) {
	owner := newTestSigner(t)
	for _, operation := range []string{ReadBalance, ReadTransactions} {
		for _, height := range []uint64{0, 42, ^uint64(0)} {
			claim := readClaim(owner.address)
			claim.Operation, claim.Height = operation, height
			signed, err := SignRead(owner.key, claim)
			if err != nil {
				t.Fatal(err)
			}
			for replay := 0; replay < 2; replay++ {
				if got, err := VerifyReadForNetwork(claim.NID, claim.ReaderID, signed); err != nil || got != claim {
					t.Fatalf("explicit snapshot rejected: %+v, %v", got, err)
				}
			}
		}
	}
}

func TestPaymentAndReadSignaturesCannotAuthorizeEachOther(t *testing.T) {
	owner, recipient := newTestSigner(t), newTestSigner(t)
	paid := owner.sign(t, transfer(owner.address, recipient.address, 1, 1))
	asRead := SignedRead{Payload: paid.Payload, PublicKey: paid.PublicKey, Signature: paid.Signature}
	if _, err := VerifyReadForNetwork(NetworkID, "Reader1", asRead); !errors.Is(err, ErrInvalidRead) {
		t.Fatalf("payment signature authorized a read: %v", err)
	}
	claim := readClaim(owner.address)
	claim.NID = NetworkID
	read, err := SignRead(owner.key, claim)
	if err != nil {
		t.Fatal(err)
	}
	asPayment := SignedPayment{Payload: read.Payload, PublicKey: read.PublicKey, Signature: read.Signature}
	if _, err := Verify(asPayment); !errors.Is(err, ErrInvalidTransaction) {
		t.Fatalf("read signature authorized a payment: %v", err)
	}
}

func TestSignReadRejectsUnsupportedKeys(t *testing.T) {
	owner := newTestSigner(t)
	claim := readClaim(owner.address)
	otherCurve, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []*ecdsa.PrivateKey{nil, {}, otherCurve} {
		if _, err := SignRead(key, claim); !errors.Is(err, ErrInvalidPublicKey) {
			t.Fatalf("unsupported key accepted: %v", err)
		}
	}
}
