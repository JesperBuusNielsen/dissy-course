// Package snowblind implements the single-signer Snowblind construction with
// f(c,y)=cy from Fig. 4 of https://eprint.iacr.org/2023/1228.
//
// It is teaching code, not an independently audited cryptographic library.
// Suite defines a local P-384/SHA-384 instantiation, not a standardized
// Snowblind wire format. All messages are exact byte strings, not re-encoded JSON.
//
// A signer session must answer at most one challenge. Session handles enforce
// this even when copied or called concurrently; independent sessions can run in
// parallel. Never clone or roll back a process holding live sessions. Session
// persistence, crash recovery, network retries, issuance authorization, and quiz
// certification are deliberately outside this standalone package.
package snowblind

import (
	"bytes"
	"errors"
	"sync"
)

var (
	ErrEncoding = errors.New("snowblind: invalid encoding or forbidden zero")
	ErrSession  = errors.New("snowblind: session is uninitialized or already used")
	ErrResponse = errors.New("snowblind: invalid signer response")
	ErrKey      = errors.New("snowblind: uninitialized private key")
)

// PublicKey is the canonical 49-byte compressed encoding of X = xG.
type PublicKey []byte

// Valid reports whether key is a canonical, nonidentity public key for this suite.
func (key PublicKey) Valid() bool {
	_, err := decodePublicKey(key)
	return err == nil
}

// Commitment is the signer's first message: A = aG, B = bG + yH.
// Each field is a canonical 49-byte P-384 point.
type Commitment struct {
	// A commits to the signer's fresh scalar a as the point aG.
	A []byte `json:"a"`
	// B commits to the fresh scalars b and y as the point bG + yH.
	B []byte `json:"b"`
}

// Challenge is the client's blinded, nonzero scalar c, encoded in 48 bytes.
type Challenge []byte

// Response is the signer's last message. B holds scalar b, not commitment B.
// Each field is a canonical 48-byte big-endian scalar; Y must be nonzero.
type Response struct {
	// Z encodes the signer's scalar response z to the blinded challenge.
	Z []byte `json:"z"`
	// B reveals scalar b so the client can check the opening of commitment B.
	B []byte `json:"b"`
	// Y reveals the nonzero scalar y from that same opening.
	Y []byte `json:"y"`
}

// Signature contains one 49-byte point R and two 48-byte scalars Z and Y.
// Only this final signature, the public key, and the message go to a verifier.
type Signature struct {
	// R is the blinded commitment point hashed with the public key and message
	// during verification.
	R []byte `json:"r"`
	// Z and Y are the final scalar responses the verifier uses with R in the
	// Snowblind verification equation.
	Z []byte `json:"z"`
	Y []byte `json:"y"`
}

// PrivateKey is immutable after generation and may be shared between goroutines.
// MarshalBinary saves only the long-lived key; sessions cannot be serialized.
type PrivateKey struct{ x *scalar }

// GenerateKey samples a nonzero signing scalar using crypto/rand.
func GenerateKey() *PrivateKey { return &PrivateKey{x: randomScalar(true)} }

// Public returns a detached encoding, or nil for an uninitialized key.
func (key *PrivateKey) Public() PublicKey {
	if key == nil || key.x == nil {
		return nil
	}
	return base(key.x).Encode()
}

// SignerSession hides the one-use randomness. Copies share the same guard.
type SignerSession struct{ state *oneUse[signerSecrets] }

// ClientSession holds the user's private blinding state. Do not give it to the
// signer or verifier. Copies share the same one-use guard.
type ClientSession struct{ state *oneUse[clientSecrets] }

// Begin starts an independent signing session. Only Commitment goes to the user.
func (key *PrivateKey) Begin() (Commitment, *SignerSession, error) {
	if key == nil || key.x == nil {
		return Commitment{}, nil, ErrKey
	}
	s := signerSecrets{key.x, randomScalar(false), randomScalar(false), randomScalar(true)}
	A, B := makeCommitment(s.a, s.b, s.y)
	return Commitment{A.Encode(), B.Encode()}, &SignerSession{newOneUse(s)}, nil
}

// Blind commits to the exact message bytes and returns the challenge to send.
// The public key must already be authenticated by the surrounding application.
// Received encodings are validated and all retained data is detached from them.
func Blind(publicKey PublicKey, message []byte, commitment Commitment) (Challenge, *ClientSession, error) {
	X, err := decodePublicKey(publicKey)
	if err != nil {
		return nil, nil, ErrEncoding
	}
	A, err := decodePoint(commitment.A)
	if err != nil {
		return nil, nil, ErrEncoding
	}
	B, err := decodePoint(commitment.B)
	if err != nil {
		return nil, nil, ErrEncoding
	}
	s := blindMessage(X, A, B, bytes.Clone(message), randomScalar(true), randomScalar(true), randomScalar(false))
	return s.c.Encode(), &ClientSession{newOneUse(s)}, nil
}

// Respond consumes this session, including on malformed input. It never returns
// a second response, even for the same challenge. Cache/transport a returned
// Response if needed; do not restore the randomness to attempt a retry.
func (session *SignerSession) Respond(challenge Challenge) (Response, error) {
	if session == nil {
		return Response{}, ErrSession
	}
	s, err := session.state.take()
	if err != nil {
		return Response{}, err
	}
	c, err := decodeScalar(challenge, true)
	if err != nil {
		return Response{}, err
	}
	return answerChallenge(s, c), nil
}

// Unblind consumes this session, checks the signer's response, and produces a
// signature. Invalid responses fail closed; a fresh attempt needs a new session.
func (session *ClientSession) Unblind(response Response) (Signature, error) {
	if session == nil {
		return Signature{}, ErrSession
	}
	s, err := session.state.take()
	if err != nil {
		return Signature{}, err
	}
	z, err := decodeScalar(response.Z, false)
	if err != nil {
		return Signature{}, err
	}
	b, err := decodeScalar(response.B, false)
	if err != nil {
		return Signature{}, err
	}
	y, err := decodeScalar(response.Y, true)
	if err != nil {
		return Signature{}, err
	}
	return s.unblind(z, b, y)
}

// Verify accepts only canonical encodings and checks the exact message bytes.
func Verify(publicKey PublicKey, message []byte, signature Signature) bool {
	X, err := decodePublicKey(publicKey)
	if err != nil {
		return false
	}
	R, err := decodePoint(signature.R)
	if err != nil {
		return false
	}
	Z, err := decodeScalar(signature.Z, false)
	if err != nil {
		return false
	}
	Y, err := decodeScalar(signature.Y, true)
	return err == nil && verifySignature(X, message, R, Z, Y)
}

// The mutex lives behind a pointer so copying a public handle cannot copy or
// reset consumption. Taking a session removes retained secrets; this is not a
// secure-memory-erasure guarantee in Go.
type oneUse[T any] struct {
	mu    sync.Mutex
	used  bool
	value T
}

// newOneUse places one exchange's secrets behind a guard shared by all copies
// of the session handle.
func newOneUse[T any](value T) *oneUse[T] { return &oneUse[T]{value: value} }

// take transfers the secrets to the first caller and marks the session used in
// the same critical section.
func (state *oneUse[T]) take() (T, error) {
	var zero T
	if state == nil {
		return zero, ErrSession
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.used {
		return zero, ErrSession
	}
	state.used = true
	value := state.value
	state.value = zero
	return value, nil
}
