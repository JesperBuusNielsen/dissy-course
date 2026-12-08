package walletkey_test

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/JesperBuusNielsen/dissy-course/walletkey"
	"golang.org/x/crypto/argon2"
)

const password = " secreté 🔑  "

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := walletkey.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if key.Curve != elliptic.P384() {
		t.Fatal("Generate did not return a P-384 key")
	}
	return key
}

func export(t *testing.T, key *ecdsa.PrivateKey, pin string) []byte {
	t.Helper()
	file, err := walletkey.Export(key, pin, 3)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func checkSameKey(t *testing.T, got, want *ecdsa.PrivateKey) {
	t.Helper()
	if got == nil || got.Curve != elliptic.P384() || got.D.Cmp(want.D) != 0 ||
		got.X.Cmp(want.X) != 0 || got.Y.Cmp(want.Y) != 0 {
		t.Fatal("opened key differs from original")
	}
	probe := sha512.Sum384([]byte("The recovered key still signs the original account's payments."))
	signature, err := ecdsa.SignASN1(rand.Reader, got, probe[:])
	if err != nil || !ecdsa.VerifyASN1(&want.PublicKey, probe[:], signature) {
		t.Fatalf("signing with recovered key failed: %v", err)
	}
}

func reject(t *testing.T, file []byte, pin string) {
	t.Helper()
	key, err := walletkey.Open(file, pin)
	if err == nil || key != nil {
		t.Fatalf("Open returned key=%v, error=%v; want no key and an error", key != nil, err)
	}
}

func object(t *testing.T, file []byte) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal(file, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func changed(t *testing.T, file []byte, mutate func(map[string]any)) []byte {
	t.Helper()
	value := object(t, file)
	mutate(value)
	result, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestRoundTripPreservesTheSigningKeyAndUsesFreshRandomness(t *testing.T) {
	key := newKey(t)
	first := export(t, key, password)
	second := export(t, key, password)
	for _, file := range [][]byte{first, second} {
		opened, err := walletkey.Open(file, password)
		if err != nil {
			t.Fatal(err)
		}
		checkSameKey(t, opened, key)
	}
	a, b := object(t, first), object(t, second)
	if a["kdf"].(map[string]any)["salt"] == b["kdf"].(map[string]any)["salt"] ||
		a["cipher"].(map[string]any)["nonce"] == b["cipher"].(map[string]any)["nonce"] ||
		a["ciphertext"] == b["ciphertext"] {
		t.Fatal("two exports reused their salt, nonce, or ciphertext")
	}
}

func TestPasswordBytesAndAuthenticatedFieldsMatter(t *testing.T) {
	file := export(t, newKey(t), password)
	for _, pin := range []string{"wrong", strings.TrimSpace(password), " secrete\u0301 🔑  "} {
		reject(t, file, pin)
	}
	for _, change := range []func(map[string]any){
		func(f map[string]any) {
			f["kdf"].(map[string]any)["salt"] = base64.RawURLEncoding.EncodeToString(make([]byte, 16))
		},
		func(f map[string]any) {
			f["cipher"].(map[string]any)["nonce"] = base64.RawURLEncoding.EncodeToString(make([]byte, 12))
		},
		func(f map[string]any) { f["kdf"].(map[string]any)["iterations"] = 4 },
	} {
		reject(t, changed(t, file, change), password)
	}
	for _, atEnd := range []bool{false, true} {
		reject(t, changed(t, file, func(f map[string]any) {
			data, err := base64.RawURLEncoding.DecodeString(f["ciphertext"].(string))
			if err != nil {
				t.Fatal(err)
			}
			position := 0
			if atEnd {
				position = len(data) - 1
			}
			data[position] ^= 1
			f["ciphertext"] = base64.RawURLEncoding.EncodeToString(data)
		}), password)
	}
}

func TestHarmlessJSONRepresentationsDoNotChangeAuthentication(t *testing.T) {
	key := newKey(t)
	file := export(t, key, password)
	// Maps sort object members differently from the specified authenticated
	// header. The reader must reconstruct that header from validated values.
	remarshaled, err := json.MarshalIndent(object(t, file), "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	for _, changed := range [][]byte{
		append(append([]byte(" \n\t"), remarshaled...), '\n'),
		bytes.ReplaceAll(remarshaled, []byte("\n"), []byte("\r\n")),
		bytes.ReplaceAll(remarshaled, []byte(`"format"`), []byte(`"\u0066ormat"`)),
		bytes.ReplaceAll(remarshaled, []byte(`"Argon2id"`), []byte(`"\u0041rgon2id"`)),
		bytes.ReplaceAll(remarshaled, []byte(`"iterations": 3`), []byte(`"iterations": 3.0e0`)),
	} {
		got, err := walletkey.Open(changed, password)
		if err != nil {
			t.Fatal(err)
		}
		checkSameKey(t, got, key)
	}
}

func TestRejectsUnsupportedAndMalformedFiles(t *testing.T) {
	file := export(t, newKey(t), password)
	mutations := []struct {
		name   string
		change func(map[string]any)
	}{
		{"format", func(f map[string]any) { f["format"] = "another-wallet" }},
		{"old version", func(f map[string]any) { f["version"] = 1 }},
		{"missing field", func(f map[string]any) { delete(f, "version") }},
		{"case changed", func(f map[string]any) { f["Version"] = f["version"]; delete(f, "version") }},
		{"unknown field", func(f map[string]any) { f["extra"] = true }},
		{"unknown kdf field", func(f map[string]any) { f["kdf"].(map[string]any)["extra"] = true }},
		{"unknown cipher field", func(f map[string]any) { f["cipher"].(map[string]any)["extra"] = true }},
		{"null kdf", func(f map[string]any) { f["kdf"] = nil }},
		{"wrong kdf", func(f map[string]any) { f["kdf"].(map[string]any)["name"] = "Argon2i" }},
		{"wrong kdf version", func(f map[string]any) { f["kdf"].(map[string]any)["version"] = 16 }},
		{"wrong memory", func(f map[string]any) { f["kdf"].(map[string]any)["memoryKiB"] = 65535 }},
		{"too few passes", func(f map[string]any) { f["kdf"].(map[string]any)["iterations"] = 2 }},
		{"too many passes", func(f map[string]any) { f["kdf"].(map[string]any)["iterations"] = 257 }},
		{"fractional passes", func(f map[string]any) { f["kdf"].(map[string]any)["iterations"] = 3.5 }},
		{"string passes", func(f map[string]any) { f["kdf"].(map[string]any)["iterations"] = "3" }},
		{"null passes", func(f map[string]any) { f["kdf"].(map[string]any)["iterations"] = nil }},
		{"parallel lanes", func(f map[string]any) { f["kdf"].(map[string]any)["parallelism"] = 2 }},
		{"wrong cipher", func(f map[string]any) { f["cipher"].(map[string]any)["name"] = "AES-CBC" }},
		{"wrong tag", func(f map[string]any) { f["cipher"].(map[string]any)["tagBits"] = 32 }},
		{"short salt", func(f map[string]any) { f["kdf"].(map[string]any)["salt"] = "AA" }},
		{"padded nonce", func(f map[string]any) { c := f["cipher"].(map[string]any); c["nonce"] = c["nonce"].(string) + "=" }},
		{"short ciphertext", func(f map[string]any) { f["ciphertext"] = base64.RawURLEncoding.EncodeToString(make([]byte, 16)) }},
		{"large ciphertext", func(f map[string]any) { f["ciphertext"] = base64.RawURLEncoding.EncodeToString(make([]byte, 4097)) }},
	}
	for _, change := range mutations {
		t.Run(change.name, func(t *testing.T) { reject(t, changed(t, file, change.change), password) })
	}
	compact, err := json.Marshal(object(t, file))
	if err != nil {
		t.Fatal(err)
	}
	for name, malformed := range map[string][]byte{
		"empty":           nil,
		"not JSON":        []byte("not JSON"),
		"not object":      []byte("[]"),
		"oversize":        bytes.Repeat([]byte(" "), 16385),
		"invalid UTF8":    append([]byte{0xff}, file...),
		"trailing object": append(bytes.Clone(file), []byte("{}")...),
		"protected v1":    []byte(`{"protected":"e30","ciphertext":"AAAA"}`),
		"duplicate root":  bytes.Replace(compact, []byte(`"format":`), []byte(`"format":"dissy-wallet-key","format":`), 1),
		"escaped root":    bytes.Replace(compact, []byte(`"format":`), []byte(`"\u0066ormat":"dissy-wallet-key","format":`), 1),
		"duplicate kdf":   bytes.Replace(compact, []byte(`"iterations":`), []byte(`"iterations":3,"iterations":`), 1),
		"escaped cipher":  bytes.Replace(compact, []byte(`"nonce":`), []byte(`"\u006eonce":"AAAAAAAAAAAAAAAA","nonce":`), 1),
	} {
		t.Run(name, func(t *testing.T) { reject(t, malformed, password) })
	}
}

func TestExportAndOpenRejectInvalidPasswords(t *testing.T) {
	key := newKey(t)
	file := export(t, key, password)
	for _, pin := range []string{"", string([]byte{0xff}), strings.Repeat("x", 1025), strings.Repeat("🔑", 513)} {
		if output, err := walletkey.Export(key, pin, 3); err == nil || output != nil {
			t.Fatal("Export accepted an invalid password")
		}
		reject(t, file, pin)
	}
	// A supplementary Unicode character counts as two UTF-16 code units,
	// matching the browser's limit rather than counting UTF-8 bytes or runes.
	for _, pin := range []string{strings.Repeat("x", 1024), strings.Repeat("🔑", 512)} {
		got, err := walletkey.Open(export(t, key, pin), pin)
		if err != nil {
			t.Fatal(err)
		}
		checkSameKey(t, got, key)
	}
}

func TestDeeplyNestedMalformedFileReturnsError(t *testing.T) {
	// This fits inside the file-size bound but is not a wallet envelope.
	file := strings.Repeat("[", 8191) + "0" + strings.Repeat("]", 8191)
	reject(t, []byte(file), password)
}

func TestExportRejectsBadKeysAndWorkParameters(t *testing.T) {
	key := newKey(t)
	other := newKey(t)
	wrongCurve, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]*ecdsa.PrivateKey{
		"nil":             nil,
		"empty":           {},
		"wrong curve":     wrongCurve,
		"missing scalar":  {PublicKey: key.PublicKey},
		"zero scalar":     {PublicKey: key.PublicKey, D: new(big.Int)},
		"large scalar":    {PublicKey: key.PublicKey, D: elliptic.P384().Params().N},
		"negative scalar": {PublicKey: key.PublicKey, D: big.NewInt(-1)},
		"mismatched pair": {PublicKey: key.PublicKey, D: other.D},
		"missing x":       {PublicKey: ecdsa.PublicKey{Curve: elliptic.P384(), Y: key.Y}, D: key.D},
		"missing y":       {PublicKey: ecdsa.PublicKey{Curve: elliptic.P384(), X: key.X}, D: key.D},
		"negative x":      {PublicKey: ecdsa.PublicKey{Curve: elliptic.P384(), X: big.NewInt(-1), Y: key.Y}, D: key.D},
		"negative y":      {PublicKey: ecdsa.PublicKey{Curve: elliptic.P384(), X: key.X, Y: big.NewInt(-1)}, D: key.D},
		"oversized x":     {PublicKey: ecdsa.PublicKey{Curve: elliptic.P384(), X: new(big.Int).Lsh(big.NewInt(1), 385), Y: key.Y}, D: key.D},
		"oversized y":     {PublicKey: ecdsa.PublicKey{Curve: elliptic.P384(), X: key.X, Y: new(big.Int).Lsh(big.NewInt(1), 385)}, D: key.D},
		"off curve":       {PublicKey: ecdsa.PublicKey{Curve: elliptic.P384(), X: new(big.Int), Y: new(big.Int)}, D: key.D},
	} {
		t.Run(name, func(t *testing.T) {
			if output, err := walletkey.Export(bad, password, 3); err == nil || output != nil {
				t.Fatal("Export accepted a malformed key")
			}
		})
	}
	for _, passes := range []uint32{0, 2, 257, ^uint32(0)} {
		if output, err := walletkey.Export(key, password, passes); err == nil || output != nil {
			t.Fatal("Export accepted unsupported work parameters")
		}
	}
}

func TestAuthenticatedPlaintextMustContainAConsistentP384Key(t *testing.T) {
	key := newKey(t)
	valid := jwkForKey(key)
	other := newKey(t)
	for name, mutate := range map[string]func(map[string]string){
		"wrong type":    func(j map[string]string) { j["kty"] = "RSA" },
		"wrong curve":   func(j map[string]string) { j["crv"] = "P-256" },
		"public only":   func(j map[string]string) { delete(j, "d") },
		"unknown field": func(j map[string]string) { j["account"] = "claim" },
		"short scalar":  func(j map[string]string) { j["d"] = base64.RawURLEncoding.EncodeToString(make([]byte, 47)) },
		"zero scalar":   func(j map[string]string) { j["d"] = base64.RawURLEncoding.EncodeToString(make([]byte, 48)) },
		"large scalar": func(j map[string]string) {
			j["d"] = base64.RawURLEncoding.EncodeToString(elliptic.P384().Params().N.FillBytes(make([]byte, 48)))
		},
		"mismatched pair":  func(j map[string]string) { j["d"] = jwkForKey(other)["d"] },
		"point off curve":  func(j map[string]string) { j["x"] = base64.RawURLEncoding.EncodeToString(make([]byte, 48)) },
		"wrong coordinate": func(j map[string]string) { j["y"] = base64.RawURLEncoding.EncodeToString(make([]byte, 47)) },
	} {
		t.Run(name, func(t *testing.T) {
			copy := jwkForKey(key)
			mutate(copy)
			plaintext, err := json.Marshal(copy)
			if err != nil {
				t.Fatal(err)
			}
			reject(t, independentlySeal(t, plaintext), password)
		})
	}
	plain, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := walletkey.Open(independentlySeal(t, plain), password)
	if err != nil {
		t.Fatal(err)
	}
	checkSameKey(t, opened, key)
	reject(t, independentlySeal(t, []byte("not a JWK")), password)
	// The browser's inner JWK reader uses JSON.parse, whose last duplicate
	// wins. Match that policy for authenticated plaintext; the outer file
	// and authenticated header have the stricter duplicate rejection above.
	duplicate := bytes.Replace(plain, []byte(`"kty":`), []byte(`"kty":"RSA","kty":`), 1)
	opened, err = walletkey.Open(independentlySeal(t, duplicate), password)
	if err != nil {
		t.Fatal(err)
	}
	checkSameKey(t, opened, key)
}

func jwkForKey(key *ecdsa.PrivateKey) map[string]string {
	encode := func(integer *big.Int) string {
		return base64.RawURLEncoding.EncodeToString(integer.FillBytes(make([]byte, 48)))
	}
	return map[string]string{"kty": "EC", "crv": "P-384", "x": encode(key.X), "y": encode(key.Y), "d": encode(key.D)}
}

// Construct authenticated files independently of Export to reach the
// post-authentication key validation and check the documented AAD encoding.
func independentlySeal(t *testing.T, plaintext []byte) []byte {
	t.Helper()
	salt, nonce := make([]byte, 16), make([]byte, 12)
	rand.Read(salt)
	rand.Read(nonce)
	key := argon2.IDKey([]byte(password), salt, 3, 65536, 1, 32)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	header := fmt.Sprintf(`{"format":"dissy-wallet-key","version":2,"kdf":{"name":"Argon2id","version":19,"memoryKiB":65536,"iterations":3,"parallelism":1,"salt":"%s"},"cipher":{"name":"AES-256-GCM","nonce":"%s","tagBits":128}}`,
		base64.RawURLEncoding.EncodeToString(salt), base64.RawURLEncoding.EncodeToString(nonce))
	aad := append([]byte("DISSY wallet key file v2\x00"), header...)
	ciphertext := gcm.Seal(nil, nonce, plaintext, aad)
	return []byte(header[:len(header)-1] + `,"ciphertext":"` + base64.RawURLEncoding.EncodeToString(ciphertext) + `"}`)
}
