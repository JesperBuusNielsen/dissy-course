package payment

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	ReadBalance      = "balance"
	ReadTransactions = "transactions"
)

var (
	ErrInvalidRead     = errors.New("invalid account read authorization")
	ErrReaderMismatch  = errors.New("read authorization names another reader")
	ErrAccountMismatch = errors.New("account does not match public key")
)

// ReadClaim authorizes one registered reader to read one owner's account at an
// explicit historical height. Replaying it authorizes that same read, not a
// fresh balance or another height. RequestID correlates requests and replies;
// it does not establish freshness.
type ReadClaim struct {
	// NID identifies the bank for which the owner permits the read.
	NID string `json:"nid"`
	// Account names the account whose public key must verify the owner's
	// signature.
	Account string `json:"account"`
	// ReaderID binds permission to the registered reader whose transport
	// identity the bank can verify.
	ReaderID string `json:"readerID"`
	// RequestID lets the reader correlate a request with its replies. It can
	// remain the same on retry.
	RequestID string `json:"requestID"`
	// Operation distinguishes permission to inspect the balance from permission
	// to inspect the transaction list.
	Operation string `json:"operation"`
	// Height selects one snapshot. Reusing the authorization cannot reveal a
	// later account state.
	Height uint64 `json:"height"`
}

// SignedRead preserves the exact owner-signed JSON bytes, using the same
// ordinary P-384/SHA-384 and raw r || s encoding as SignedPayment. The strict
// ReadClaim schema is disjoint from the signed payment schema.
type SignedRead struct {
	// Payload holds the original signed JSON so verification can use the bytes
	// the owner authorized.
	Payload []byte `json:"payload"`
	// PublicKey supplies the verifying key. Its hash must equal the account
	// named in Payload.
	PublicKey string `json:"publicKey"`
	// Signature authenticates Payload using the same fixed-width encoding as a
	// signed payment.
	Signature string `json:"signature"`
}

// VerifyReadForNetwork authenticates the original bytes before interpreting
// them. readerID must come from the registered, authenticated transport peer,
// never from an unverified field in the request.
func VerifyReadForNetwork(nid, readerID string, signed SignedRead) (ReadClaim, error) {
	raw, publicKey, err := parsePublicKey(signed.PublicKey)
	if err != nil {
		return ReadClaim{}, err
	}
	if !verifySignature(publicKey, signed.Payload, signed.Signature) {
		return ReadClaim{}, ErrInvalidSignature
	}
	claim, err := decodeReadClaim(signed.Payload)
	if err != nil {
		return ReadClaim{}, err
	}
	if err := validateReadClaim(nid, readerID, claim); err != nil {
		return ReadClaim{}, err
	}
	address := sha256.Sum256(raw)
	if claim.Account != hex.EncodeToString(address[:]) {
		return ReadClaim{}, ErrAccountMismatch
	}
	return claim, nil
}

// SignRead is a client-side helper. Signing consumes cryptographic randomness;
// call it outside deterministic actors, just as the browser signs outside DISSY.
func SignRead(key *ecdsa.PrivateKey, claim ReadClaim) (SignedRead, error) {
	if err := validateReadClaim(claim.NID, claim.ReaderID, claim); err != nil {
		return SignedRead{}, err
	}
	if key == nil || key.Curve != elliptic.P384() || key.D == nil || key.X == nil || key.Y == nil ||
		!key.Curve.IsOnCurve(key.X, key.Y) {
		return SignedRead{}, ErrInvalidPublicKey
	}
	publicKey := hex.EncodeToString(elliptic.Marshal(key.Curve, key.X, key.Y))
	account, err := Address(publicKey)
	if err != nil {
		return SignedRead{}, err
	}
	if account != claim.Account {
		return SignedRead{}, ErrAccountMismatch
	}
	payload, err := json.Marshal(claim)
	if err != nil {
		return SignedRead{}, err
	}
	digest := sha512.Sum384(payload)
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return SignedRead{}, err
	}
	signature := make([]byte, 96)
	r.FillBytes(signature[:48])
	s.FillBytes(signature[48:])
	return SignedRead{Payload: payload, PublicKey: publicKey, Signature: hex.EncodeToString(signature)}, nil
}

// validateReadClaim checks the requested operation and binds it to the expected
// network and reader. Signature verification separately authenticates the
// account owner.
func validateReadClaim(nid, readerID string, claim ReadClaim) error {
	if nid == "" || claim.NID != nid {
		return ErrNetwork
	}
	if !lowerHex(claim.Account, sha256.Size) {
		return ErrInvalidAddress
	}
	if strings.TrimSpace(readerID) == "" || claim.ReaderID != readerID {
		return ErrReaderMismatch
	}
	if strings.TrimSpace(claim.RequestID) == "" {
		return ErrInvalidRead
	}
	switch claim.Operation {
	case ReadBalance, ReadTransactions:
		return nil
	default:
		return ErrInvalidRead
	}
}

// The exact field set makes the authorization unambiguous across readers and
// prevents a payment signature from being interpreted as read permission.
func decodeReadClaim(payload []byte) (ReadClaim, error) {
	invalid := func() (ReadClaim, error) { return ReadClaim{}, ErrInvalidRead }
	if !utf8.Valid(payload) {
		return invalid()
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return invalid()
	}
	seen := make(map[string]bool)
	for decoder.More() {
		token, err := decoder.Token()
		name, ok := token.(string)
		if err != nil || !ok || seen[name] {
			return invalid()
		}
		switch name {
		case "nid", "account", "readerID", "requestID", "operation", "height":
		default:
			return invalid()
		}
		seen[name] = true
		var value json.RawMessage
		if decoder.Decode(&value) != nil || bytes.Equal(value, []byte("null")) {
			return invalid()
		}
	}
	if _, err := decoder.Token(); err != nil || decoder.Decode(new(any)) != io.EOF {
		return invalid()
	}
	if len(seen) != 6 {
		return invalid()
	}
	var claim ReadClaim
	if json.Unmarshal(payload, &claim) != nil {
		return invalid()
	}
	return claim, nil
}
