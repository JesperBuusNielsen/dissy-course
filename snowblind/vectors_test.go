package snowblind

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// Pinned local suite vector, calculated independently with CIRCL v1.6.5's
// P384.HashToElement and HashToScalar and the Figure 4 equations.
func TestConstructionMatchesReferenceTranscript(t *testing.T) {
	ref := map[string]string{
		"A": "0211de24a2c251c777573cac5ea025e467f208e51dbff98fc54f6661cbe56583b037882f4a1ca297e60abcdbc3836d84bc",
		"B": "026e05575b04987e2cda0b2b7bbe62744d966a2e86bd53c5e3caabc62371cf99fe2253c21b28e98c3c5b1a3df84fa8fb31",
		"H": "02771afae32c6c49f8cb1491369632172a71eb57494e46740c3863355728d5dbe3fd618693db3a7bf518dd96284dc9f4c3",
		"R": "0318f733cb7e05db90a682041402a6378090dd6ba12e4ec7e95546b945828191c4ffffd30f4914c2ef89d7b45f6c46a4f9",
		"X": "03077a41d4606ffa1464793c7e5fdc7d98cb9d3910202dcd06bea4f240d3566da6b408bbae5026580d02d7e5c70500c831",
		"Y": "00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000008f",
		"Z": "9e2979ad3ef2fdd26ef06fbba9656ea9ec0871e9c64c22816caa483ededea555a2b87f3f6c6c165a083864528a6dd3bc",
		"b": "000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000007",
		"c": "82638222e96e7a3ea4525463ee3f18aca053e0b5b87df1da0e73c2ff42f803baded08307cc3d4a54a68438e0869ad871",
		"e": "cb6f43e3ef9d163feb8c5f512c21d44663c8b2dd8352b3df7b34a11809fc8cb5c8f3031f61b7decc649e34e6684586c8",
		"y": "00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000b",
		"z": "ced3c680173dc2132e9ce0e1b6222e40aacff76cc83c2d1f66b74ac85e859d21374008dcc8dc1d3aa849be448da34f66",
	}
	check := func(name string, got []byte) {
		t.Helper()
		if hex.EncodeToString(got) != ref[name] {
			t.Errorf("%s = %x, want %s", name, got, ref[name])
		}
	}
	x, a, b, y := vectorScalar(3), vectorScalar(5), vectorScalar(7), vectorScalar(11)
	alpha, beta, r := vectorScalar(13), vectorScalar(17), vectorScalar(19)
	message := []byte("Snowblind appendix test message")
	key := &PrivateKey{x: x}
	check("H", h.Encode())
	check("X", key.Public())
	A, B := makeCommitment(a, b, y)
	check("A", A.Encode())
	check("B", B.Encode())
	X := base(x)
	secrets := blindMessage(X, A, B, message, alpha, beta, r)
	check("R", secrets.R.Encode())
	check("e", hashChallenge(X, message, secrets.R).Encode())
	check("c", secrets.c.Encode())
	signer := SignerSession{state: newOneUse(signerSecrets{x: x, a: a, b: b, y: y})}
	response, err := signer.Respond(secrets.c.Encode())
	if err != nil {
		t.Fatal(err)
	}
	check("z", response.Z)
	check("b", response.B)
	check("y", response.Y)
	client := ClientSession{state: newOneUse(secrets)}
	signature, err := client.Unblind(response)
	if err != nil {
		t.Fatal(err)
	}
	check("R", signature.R)
	check("Z", signature.Z)
	check("Y", signature.Y)
	if !Verify(key.Public(), message, signature) {
		t.Fatal("production Verify rejected the reference signature")
	}
}

func vectorScalar(n uint64) *scalar {
	return group.NewScalar().SetUInt64(n)
}

// a, b and r may be zero. In particular a = 0 makes the honest commitment A
// the identity, which still occupies a full point field in the transcript.
func TestIdentityCommitmentRoundTrip(t *testing.T) {
	x, zero, one := vectorScalar(3), vectorScalar(0), vectorScalar(1)
	key := &PrivateKey{x: x}
	A, B := makeCommitment(zero, zero, one)
	if !A.IsIdentity() || !bytes.Equal(A.Encode(), make([]byte, PointSize)) {
		t.Fatalf("unexpected identity encoding %x", A.Encode())
	}
	if PublicKey(A.Encode()).Valid() {
		t.Fatal("identity accepted as an issuer key")
	}
	if !key.Public().Valid() {
		t.Fatal("canonical nonidentity key rejected")
	}
	signer := SignerSession{state: newOneUse(signerSecrets{x: x, a: zero, b: zero, y: one})}
	message := []byte("identity commitment")
	c, client, err := Blind(key.Public(), message, Commitment{A.Encode(), B.Encode()})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := signer.Respond(c)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := client.Unblind(answer)
	if err != nil || !Verify(key.Public(), message, sig) {
		t.Fatalf("identity commitment failed: %v", err)
	}
}
