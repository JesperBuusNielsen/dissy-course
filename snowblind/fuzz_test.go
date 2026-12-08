package snowblind_test

import (
	"testing"

	"github.com/JesperBuusNielsen/dissy-course/snowblind"
)

func FuzzVerify(f *testing.F) {
	e := prepare(f, snowblind.GenerateKey(), []byte("fuzz signature"))
	signature := e.finish(f)
	f.Add([]byte(e.public), e.message, signature.R, signature.Z, signature.Y)
	f.Add([]byte{}, []byte{}, []byte{}, []byte{}, []byte{})
	f.Fuzz(func(t *testing.T, public, message, r, z, y []byte) {
		snowblind.Verify(public, message, snowblind.Signature{R: r, Z: z, Y: y})
	})
}

func FuzzBlind(f *testing.F) {
	key := snowblind.GenerateKey()
	commitment, _, err := key.Begin()
	if err != nil {
		f.Fatal(err)
	}
	f.Add([]byte(key.Public()), []byte("fuzz blinding"), commitment.A, commitment.B)
	f.Add([]byte{}, []byte{}, []byte{}, []byte{})
	f.Fuzz(func(t *testing.T, public, message, a, b []byte) {
		snowblind.Blind(public, message, snowblind.Commitment{A: a, B: b})
	})
}

func FuzzRespond(f *testing.F) {
	key := snowblind.GenerateKey()
	e := prepare(f, key, []byte("fuzz challenge"))
	f.Add([]byte(e.challenge))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, challenge []byte) {
		_, signer, err := key.Begin()
		if err != nil {
			t.Fatal(err)
		}
		signer.Respond(challenge)
	})
}

func FuzzUnblind(f *testing.F) {
	key := snowblind.GenerateKey()
	e := prepare(f, key, []byte("fuzz response"))
	response := e.response(f)
	f.Add(response.Z, response.B, response.Y)
	f.Add([]byte{}, []byte{}, []byte{})
	f.Fuzz(func(t *testing.T, z, b, y []byte) {
		// A fresh session for every adversarial response; no reuse of blindings.
		e := prepare(t, key, []byte("fuzz response"))
		e.client.Unblind(snowblind.Response{Z: z, B: b, Y: y})
	})
}
