package walletkey

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/base64"
	"encoding/json"
	"unicode/utf8"
)

// privateJWK is the plaintext inside a wallet backup. X and Y describe the
// public P-384 point and D is the signing secret.
type privateJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	D   string `json:"d"`
}

// encodePrivateKey checks that the public point and secret scalar belong
// together, then encodes them as a JSON Web Key.
func encodePrivateKey(key *ecdsa.PrivateKey) ([]byte, error) {
	if key == nil || key.Curve != elliptic.P384() || key.D == nil || key.X == nil || key.Y == nil {
		return nil, errInvalidKey
	}
	scalar, err := key.Bytes()
	if err != nil {
		return nil, errInvalidKey
	}
	defer clear(scalar)
	derived, err := ecdsa.ParseRawPrivateKey(elliptic.P384(), scalar)
	if err != nil {
		return nil, errInvalidKey
	}
	public, err := key.PublicKey.Bytes()
	if err != nil {
		return nil, errInvalidKey
	}
	derivedPublic, err := derived.PublicKey.Bytes()
	if err != nil || !bytes.Equal(public, derivedPublic) {
		return nil, errInvalidKey
	}
	return json.Marshal(privateJWK{"EC", "P-384",
		base64.RawURLEncoding.EncodeToString(public[1:49]),
		base64.RawURLEncoding.EncodeToString(public[49:]),
		base64.RawURLEncoding.EncodeToString(scalar)})
}

// decodePrivateKey reconstructs the signing key from authenticated plaintext
// and checks that the stored coordinates match its public point.
func decodePrivateKey(plaintext []byte) (*ecdsa.PrivateKey, error) {
	if !utf8.Valid(plaintext) {
		return nil, errInvalidKey
	}
	// Match the browser's ordinary JSON.parse policy for the authenticated JWK:
	// a later duplicate replaces an earlier member. The outer file is stricter.
	var value any
	if err := json.Unmarshal(plaintext, &value); err != nil {
		return nil, errInvalidKey
	}
	jwk, ok := exactObject(value, "kty", "crv", "x", "y", "d")
	if !ok || jwk["kty"] != "EC" || jwk["crv"] != "P-384" {
		return nil, errInvalidKey
	}
	x, err := decodeBase64(jwk["x"], 48, 48)
	if err != nil {
		return nil, errInvalidKey
	}
	y, err := decodeBase64(jwk["y"], 48, 48)
	if err != nil {
		return nil, errInvalidKey
	}
	scalar, err := decodeBase64(jwk["d"], 48, 48)
	if err != nil {
		return nil, errInvalidKey
	}
	defer clear(scalar)
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P384(), scalar)
	if err != nil {
		return nil, errInvalidKey
	}
	public, err := key.PublicKey.Bytes()
	if err != nil || !bytes.Equal(public[1:49], x) || !bytes.Equal(public[49:], y) {
		return nil, errInvalidKey
	}
	return key, nil
}
