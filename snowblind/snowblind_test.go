package snowblind_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/JesperBuusNielsen/dissy-course/snowblind"
)

type exchange struct {
	key        *snowblind.PrivateKey
	public     snowblind.PublicKey
	message    []byte
	commitment snowblind.Commitment
	challenge  snowblind.Challenge
	signer     *snowblind.SignerSession
	client     *snowblind.ClientSession
}

func prepare(t testing.TB, key *snowblind.PrivateKey, message []byte) *exchange {
	t.Helper()
	commitment, signer, err := key.Begin()
	if err != nil {
		t.Fatal(err)
	}
	public := key.Public()
	challenge, client, err := snowblind.Blind(public, message, commitment)
	if err != nil {
		t.Fatal(err)
	}
	return &exchange{key, public, message, commitment, challenge, signer, client}
}

func (e *exchange) response(t testing.TB) snowblind.Response {
	t.Helper()
	response, err := e.signer.Respond(e.challenge)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func (e *exchange) finish(t testing.TB) snowblind.Signature {
	t.Helper()
	signature, err := e.client.Unblind(e.response(t))
	if err != nil {
		t.Fatal(err)
	}
	if !snowblind.Verify(e.public, e.message, signature) {
		t.Fatal("honest exchange produced an invalid signature")
	}
	return signature
}

func TestIndependentInterleavedSessions(t *testing.T) {
	key := snowblind.GenerateKey()
	const count = 12
	exchanges := make([]*exchange, count)
	for i := range exchanges {
		exchanges[i] = prepare(t, key, []byte(fmt.Sprintf("message %d", i)))
	}
	// Open every session before completing any: no sequential-signing restriction.
	for i := len(exchanges) - 1; i >= 0; i-- {
		exchanges[i].finish(t)
	}
}

func TestIndependentConcurrentSessions(t *testing.T) {
	key := snowblind.GenerateKey()
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			prepare(t, key, []byte(fmt.Sprintf("parallel message %d", i))).finish(t)
		}(i)
	}
	wg.Wait()
}

func TestMessageAndKeyBinding(t *testing.T) {
	key := snowblind.GenerateKey()
	for _, message := range [][]byte{nil, []byte(""), []byte("mastered\x00challenge"), []byte("æøå 🦉")} {
		e := prepare(t, key, message)
		signature := e.finish(t)
		other := append(bytes.Clone(message), '!')
		if snowblind.Verify(e.public, other, signature) {
			t.Fatal("signature verified for a different message")
		}
		if snowblind.Verify(snowblind.GenerateKey().Public(), message, signature) {
			t.Fatal("signature verified under a different public key")
		}
	}
}

func TestSessionResponseCannotBeSubstituted(t *testing.T) {
	key := snowblind.GenerateKey()
	a := prepare(t, key, []byte("first"))
	b := prepare(t, key, []byte("second"))
	if _, err := a.client.Unblind(b.response(t)); err == nil {
		t.Fatal("accepted another session's opening and response")
	}
}

func TestSignerSessionSingleUseAcrossCopies(t *testing.T) {
	e := prepare(t, snowblind.GenerateKey(), []byte("one response"))
	copyOfSession := *e.signer
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			session := e.signer
			if i%2 == 0 {
				session = &copyOfSession
			}
			if _, err := session.Respond(e.challenge); err == nil {
				successes.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if got := successes.Load(); got != 1 {
		t.Fatalf("one commitment answered %d times, want exactly one", got)
	}
}

func TestClientSessionSingleUseAcrossCopies(t *testing.T) {
	e := prepare(t, snowblind.GenerateKey(), []byte("one unblinding"))
	response := e.response(t)
	copyOfSession := *e.client
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			session := e.client
			if i%2 == 0 {
				session = &copyOfSession
			}
			if _, err := session.Unblind(response); err == nil {
				successes.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if got := successes.Load(); got != 1 {
		t.Fatalf("one client session unblinded %d times, want exactly one", got)
	}
}

func TestInputsAndOutputsDoNotAliasSessionState(t *testing.T) {
	key := snowblind.GenerateKey()
	message := []byte("unchanged message")
	wantMessage := bytes.Clone(message)
	e := prepare(t, key, message)
	wantPublic := bytes.Clone(e.public)
	response := e.response(t)
	// Blind must retain its own message and decoded group values, not these slices.
	clear(e.public)
	clear(message)
	clear(e.commitment.A)
	clear(e.commitment.B)
	clear(e.challenge)
	if !bytes.Equal(key.Public(), wantPublic) {
		t.Fatal("mutating returned public key changed the private key")
	}
	signature, err := e.client.Unblind(response)
	if err != nil {
		t.Fatalf("mutating caller-owned slices affected the session: %v", err)
	}
	clear(response.Z)
	clear(response.B)
	clear(response.Y)
	if !snowblind.Verify(wantPublic, wantMessage, signature) {
		t.Fatal("mutating response slices affected the returned signature")
	}
}

func TestMutatingCommitmentDoesNotChangeSignerSecrets(t *testing.T) {
	e := prepare(t, snowblind.GenerateKey(), []byte("commitment copy"))
	clear(e.commitment.A)
	clear(e.commitment.B)
	e.finish(t)
}

func noncanonicalScalar(t testing.TB) []byte {
	t.Helper()
	// The scalar order itself: valid length, but outside [0, order).
	b, err := hex.DecodeString("ffffffffffffffffffffffffffffffffffffffffffffffffc7634d81f4372ddf581a0db248b0a77aecec196accc52973")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func malformedEncodings(t testing.TB) map[string][]byte {
	return map[string][]byte{
		"nil":          nil,
		"short":        make([]byte, snowblind.ScalarSize-1),
		"long":         make([]byte, snowblind.ScalarSize+1),
		"noncanonical": noncanonicalScalar(t),
		"all-ones":     bytes.Repeat([]byte{255}, snowblind.ScalarSize),
	}
}

func TestRejectMalformedChallenges(t *testing.T) {
	cases := malformedEncodings(t)
	cases["zero"] = make([]byte, snowblind.ScalarSize)
	key := snowblind.GenerateKey()
	for name, challenge := range cases {
		t.Run(name, func(t *testing.T) {
			_, signer, err := key.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := signer.Respond(challenge); err == nil {
				t.Fatal("accepted malformed or zero challenge")
			}
		})
	}
}

func TestRejectMalformedBlindInputs(t *testing.T) {
	key := snowblind.GenerateKey()
	commitment, _, err := key.Begin()
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"nil": nil, "short": make([]byte, snowblind.PointSize-1), "long": make([]byte, snowblind.PointSize+1),
		"SEC1 infinity":   {0},
		"invalid prefix":  append([]byte{1}, key.Public()[1:]...),
		"false infinity":  append([]byte{0}, key.Public()[1:]...),
		"x outside field": append([]byte{2}, bytes.Repeat([]byte{255}, snowblind.ScalarSize)...),
		"old key width":   make([]byte, 32),
	}
	for name, malformed := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := snowblind.Blind(malformed, nil, commitment); err == nil {
				t.Error("accepted malformed public key")
			}
			if _, _, err := snowblind.Blind(key.Public(), nil, snowblind.Commitment{A: malformed, B: commitment.B}); err == nil {
				t.Error("accepted malformed A")
			}
			if _, _, err := snowblind.Blind(key.Public(), nil, snowblind.Commitment{A: commitment.A, B: malformed}); err == nil {
				t.Error("accepted malformed B")
			}
		})
	}
	if _, _, err := snowblind.Blind(make([]byte, snowblind.PointSize), nil, commitment); err == nil {
		t.Fatal("accepted identity public key")
	}
}

func TestRejectMalformedResponseFields(t *testing.T) {
	key := snowblind.GenerateKey()
	for field := range 3 {
		for name, malformed := range malformedEncodings(t) {
			t.Run(fmt.Sprintf("field-%d/%s", field, name), func(t *testing.T) {
				e := prepare(t, key, []byte("response validation"))
				response := e.response(t)
				switch field {
				case 0:
					response.Z = malformed
				case 1:
					response.B = malformed
				case 2:
					response.Y = malformed
				}
				if _, err := e.client.Unblind(response); err == nil {
					t.Fatal("accepted malformed response scalar")
				}
			})
		}
	}
	for _, field := range []string{"z", "b", "y"} {
		t.Run("tampered-"+field, func(t *testing.T) {
			e := prepare(t, key, []byte("opening validation"))
			response := e.response(t)
			switch field {
			case "z":
				response.Z = make([]byte, snowblind.ScalarSize)
			case "b":
				response.B = make([]byte, snowblind.ScalarSize)
			case "y":
				response.Y = make([]byte, snowblind.ScalarSize)
			}
			if _, err := e.client.Unblind(response); err == nil {
				t.Fatal("accepted an invalid opening, response, or zero y")
			}
		})
	}
}

func TestRejectMalformedAndTamperedSignatures(t *testing.T) {
	e := prepare(t, snowblind.GenerateKey(), []byte("signature validation"))
	signature := e.finish(t)
	for _, field := range []string{"r", "z", "y"} {
		cases := malformedEncodings(t)
		cases["zero"] = make([]byte, snowblind.ScalarSize)
		for name, malformed := range cases {
			t.Run(field+"/"+name, func(t *testing.T) {
				altered := signature
				switch field {
				case "r":
					altered.R = malformed
				case "z":
					altered.Z = malformed
				case "y":
					altered.Y = malformed
				}
				if snowblind.Verify(e.public, e.message, altered) {
					t.Fatal("accepted malformed or altered signature")
				}
			})
		}
	}
	for name, public := range malformedEncodings(t) {
		t.Run("key/"+name, func(t *testing.T) {
			if snowblind.Verify(public, e.message, signature) {
				t.Fatal("accepted malformed or altered public key")
			}
		})
	}
	if snowblind.Verify(make([]byte, snowblind.PointSize), e.message, signature) {
		t.Fatal("accepted identity public key")
	}
}

func TestInvalidResponseConsumesClientSession(t *testing.T) {
	e := prepare(t, snowblind.GenerateKey(), []byte("abort session"))
	valid := e.response(t)
	if _, err := e.client.Unblind(snowblind.Response{}); err == nil {
		t.Fatal("accepted empty response")
	}
	if _, err := e.client.Unblind(valid); err == nil {
		t.Fatal("reused a client session after an invalid response")
	}
}

func TestUninitializedHandles(t *testing.T) {
	var key snowblind.PrivateKey
	var signer snowblind.SignerSession
	var client snowblind.ClientSession
	if _, _, err := key.Begin(); err == nil {
		t.Error("uninitialized key began signing")
	}
	if _, err := signer.Respond(nil); err == nil {
		t.Error("uninitialized signer responded")
	}
	if _, err := client.Unblind(snowblind.Response{}); err == nil {
		t.Error("uninitialized client unblinded")
	}
	if (*snowblind.PrivateKey)(nil).Public() != nil {
		t.Error("nil key has a public key")
	}
	if _, _, err := (*snowblind.PrivateKey)(nil).Begin(); err == nil {
		t.Error("nil key began signing")
	}
	if _, err := (*snowblind.SignerSession)(nil).Respond(nil); err == nil {
		t.Error("nil signer responded")
	}
	if _, err := (*snowblind.ClientSession)(nil).Unblind(snowblind.Response{}); err == nil {
		t.Error("nil client unblinded")
	}
}

func jsonCopy[T any](t testing.TB, value T) T {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var copied T
	if err := json.Unmarshal(encoded, &copied); err != nil {
		t.Fatal(err)
	}
	return copied
}

func TestPublicExchangeSurvivesJSONTransport(t *testing.T) {
	key := snowblind.GenerateKey()
	public := jsonCopy(t, key.Public())
	message := []byte("exact message, with\nline breaks")
	commitment, signer, err := key.Begin()
	if err != nil {
		t.Fatal(err)
	}
	challenge, client, err := snowblind.Blind(public, message, jsonCopy(t, commitment))
	if err != nil {
		t.Fatal(err)
	}
	response, err := signer.Respond(jsonCopy(t, challenge))
	if err != nil {
		t.Fatal(err)
	}
	signature, err := client.Unblind(jsonCopy(t, response))
	if err != nil {
		t.Fatal(err)
	}
	if !snowblind.Verify(public, message, jsonCopy(t, signature)) {
		t.Fatal("signature failed after transport of the three protocol messages")
	}
}
