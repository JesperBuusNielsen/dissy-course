// Package payment implements signed payments and the shared deterministic bank.
package payment

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"time"
	"unicode/utf8"
)

const (
	NetworkID      = "CSAUDUMB"
	InitialBalance = uint64(100)
	// MaxAmount is the largest integer JavaScript can represent exactly.
	MaxAmount            = uint64(1<<53 - 1)
	MaxCommentCodePoints = 280
	// DefaultValidity is the client-side lifetime when creating a new payment.
	DefaultValidity = time.Minute
)

var (
	ErrNetwork            = errors.New("unknown network ID")
	ErrInvalidAddress     = errors.New("invalid account address")
	ErrInvalidTransaction = errors.New("invalid transaction")
	ErrInvalidPublicKey   = errors.New("invalid public key")
	ErrInvalidSignature   = errors.New("invalid signature")
	ErrSenderMismatch     = errors.New("sender does not match public key")
	ErrFutureHeight       = errors.New("ledger has not reached the requested height")
)

// Transaction is the decoded payment instruction. The signed payload retains
// its original JSON bytes; verification never reconstructs those bytes from this
// struct. NID binds spending to one network. Sender and Receiver are account
// addresses, and Amount moves from Sender to Receiver. Each new payment gets a
// fresh Nonce. Retrying preserves every signed field, including Comment and
// ValidUntil. Account names and nonces use lowercase hexadecimal. Settlement
// compares ValidUntil to ordered ledger time.
// DISSYF SNIPPET PaymentTransaction BEGIN
type Transaction struct {
	NID        string    `json:"nid"`
	Sender     string    `json:"sender"`
	Receiver   string    `json:"receiver"`
	Amount     uint64    `json:"amount"`
	Nonce      string    `json:"nonce"`
	Comment    string    `json:"comment,omitempty"`
	ValidUntil time.Time `json:"validUntil"`
}

// DISSYF SNIPPET PaymentTransaction END

// SignedPayment carries an ordinary ECDSA P-384/SHA-384 payment signature.
// PublicKey is a lowercase hexadecimal SEC1 uncompressed point (97 bytes).
// Signature is lowercase hexadecimal r || s (48 bytes each), as WebCrypto
// produces it; it is not an ASN.1-encoded signature or a WebAuthn assertion.
// DISSYF SNIPPET SignedPayment BEGIN
type SignedPayment struct {
	Payload   []byte `json:"payload"` // Original signed JSON, carried as base64.
	PublicKey string `json:"publicKey"`
	Signature string `json:"signature"`
}

// DISSYF SNIPPET SignedPayment END

// VerifiedTransaction can only be obtained by successful signature verification.
// Keeping verification separate lets another driver choose the application
// order before invoking the deterministic ledger transition.
type VerifiedTransaction struct {
	transaction Transaction
	// verified distinguishes an authenticated instruction from a zero-value
	// wrapper supplied to the dummy ledger.
	verified bool
}

// Transaction returns a detached copy of the authenticated payment fields.
func (payment VerifiedTransaction) Transaction() Transaction {
	return payment.transaction
}

// SigningBytes encodes a new instruction for signing. Retain the returned bytes
// in SignedPayment.Payload; another sender may use another valid JSON encoding.
func SigningBytes(transaction Transaction) ([]byte, error) {
	return SigningBytesForNetwork(NetworkID, transaction)
}

// SigningBytesForNetwork validates the payment for the selected network and
// encodes a new instruction, including its signed network ID.
func SigningBytesForNetwork(nid string, transaction Transaction) ([]byte, error) {
	if err := validateTransaction(nid, transaction); err != nil {
		return nil, err
	}
	return json.Marshal(transaction)
}

// Address hashes the validated raw public key, independently of its JSON form.
func Address(publicKey string) (string, error) {
	raw, _, err := parsePublicKey(publicKey)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

// Verify checks the payment fields, account ownership, and ordinary signature.
// It has no state and never changes a balance or records a nonce.
func Verify(payment SignedPayment) (VerifiedTransaction, error) {
	return VerifyForNetwork(NetworkID, payment)
}

// VerifyForNetwork authenticates a payment for an explicitly selected network.
// Selecting a network does not remove its ID from the signed data.
func VerifyForNetwork(nid string, payment SignedPayment) (VerifiedTransaction, error) {
	raw, publicKey, err := parsePublicKey(payment.PublicKey)
	if err != nil {
		return VerifiedTransaction{}, err
	}
	if !verifySignature(publicKey, payment.Payload, payment.Signature) {
		return VerifiedTransaction{}, ErrInvalidSignature
	}
	transaction, err := decodeTransaction(payment.Payload)
	if err != nil {
		return VerifiedTransaction{}, err
	}
	if err := validateTransaction(nid, transaction); err != nil {
		return VerifiedTransaction{}, err
	}
	address := sha256.Sum256(raw)
	if hex.EncodeToString(address[:]) != transaction.Sender {
		return VerifiedTransaction{}, ErrSenderMismatch
	}
	return VerifiedTransaction{transaction: transaction, verified: true}, nil
}

// Accept one unambiguous instruction after authenticating its exact bytes.
// Duplicate and unknown fields are rejected rather than assigned another meaning
// by a different reader. Whitespace, field order, and string escaping are free.
func decodeTransaction(payload []byte) (Transaction, error) {
	invalid := func() (Transaction, error) { return Transaction{}, ErrInvalidTransaction }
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
		case "nid", "sender", "receiver", "amount", "nonce", "comment", "validUntil":
		default:
			return invalid()
		}
		seen[name] = true
		var value json.RawMessage
		if decoder.Decode(&value) != nil || bytes.Equal(value, []byte("null")) {
			return invalid()
		}
	}
	if _, err := decoder.Token(); err != nil {
		return invalid()
	}
	if decoder.Decode(new(any)) != io.EOF {
		return invalid()
	}
	if !seen["validUntil"] {
		return invalid()
	}
	var transaction Transaction
	if json.Unmarshal(payload, &transaction) != nil {
		return invalid()
	}
	// Equivalent timestamp spellings identify the same authenticated payment.
	transaction.ValidUntil = transaction.ValidUntil.UTC().Round(0)
	return transaction, nil
}

// validateTransaction checks the network, account and nonce formats, amount,
// comment length, and deadline before settlement sees the instruction.
func validateTransaction(nid string, transaction Transaction) error {
	if nid == "" || transaction.NID != nid {
		return ErrNetwork
	}
	if !lowerHex(transaction.Sender, sha256.Size) {
		return fmt.Errorf("sender: %w", ErrInvalidAddress)
	}
	if !lowerHex(transaction.Receiver, sha256.Size) {
		return fmt.Errorf("receiver: %w", ErrInvalidAddress)
	}
	if transaction.Amount == 0 || transaction.Amount > MaxAmount {
		return fmt.Errorf("%w: amount must be between 1 and %d", ErrInvalidTransaction, MaxAmount)
	}
	if !lowerHex(transaction.Nonce, 32) {
		return fmt.Errorf("%w: nonce must be 32 bytes of lowercase hexadecimal", ErrInvalidTransaction)
	}
	if !utf8.ValidString(transaction.Comment) || utf8.RuneCountInString(transaction.Comment) > MaxCommentCodePoints {
		return fmt.Errorf("%w: comment must contain at most %d Unicode code points", ErrInvalidTransaction, MaxCommentCodePoints)
	}
	deadline := transaction.ValidUntil.UTC()
	if deadline.IsZero() || deadline.Year() < 0 || deadline.Year() > 9999 {
		return fmt.Errorf("%w: validUntil must be a nonzero timestamp representable as UTC JSON", ErrInvalidTransaction)
	}
	return nil
}

// parsePublicKey validates the wallet's uncompressed P-384 key and returns both
// its original bytes for addressing and its verification key.
func parsePublicKey(encoded string) ([]byte, *ecdsa.PublicKey, error) {
	if !lowerHex(encoded, 97) {
		return nil, nil, ErrInvalidPublicKey
	}
	raw, _ := hex.DecodeString(encoded)
	x, y := elliptic.Unmarshal(elliptic.P384(), raw)
	if x == nil {
		return nil, nil, ErrInvalidPublicKey
	}
	return raw, &ecdsa.PublicKey{Curve: elliptic.P384(), X: x, Y: y}, nil
}

// WebCrypto encodes a P-384 signature as two fixed-width, big-endian integers.
func verifySignature(publicKey *ecdsa.PublicKey, payload []byte, encoded string) bool {
	if !lowerHex(encoded, 96) {
		return false
	}
	signature, _ := hex.DecodeString(encoded)
	r := new(big.Int).SetBytes(signature[:48])
	s := new(big.Int).SetBytes(signature[48:])
	digest := sha512.Sum384(payload)
	return ecdsa.Verify(publicKey, digest[:], r, s)
}

// lowerHex checks the canonical text form of a fixed number of bytes, used for
// addresses, nonces, and signature encodings.
func lowerHex(value string, bytes int) bool {
	if len(value) != 2*bytes {
		return false
	}
	for _, char := range value {
		if !('0' <= char && char <= '9') && !('a' <= char && char <= 'f') {
			return false
		}
	}
	return true
}
