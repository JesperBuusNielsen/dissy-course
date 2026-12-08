package walletkey

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"unicode/utf8"
)

const (
	fileFormat   = "dissy-wallet-key"
	fileVersion  = 2
	aadDomain    = "DISSY wallet key file v2\x00"
	maxFileBytes = 16384
)

// Field order is part of the fixed-schema AAD encoding, not the outer JSON's
// presentation. Every string below is a constant or canonical Base64url.
type fileHeader struct {
	Format  string       `json:"format"`
	Version int          `json:"version"`
	KDF     kdfHeader    `json:"kdf"`
	Cipher  cipherHeader `json:"cipher"`
}

// kdfHeader records the salt and the precise Argon2id cost the importer needs
// to reconstruct the encryption key.
type kdfHeader struct {
	Name        string `json:"name"`
	Version     int    `json:"version"`
	MemoryKiB   int    `json:"memoryKiB"`
	Iterations  uint32 `json:"iterations"`
	Parallelism int    `json:"parallelism"`
	Salt        string `json:"salt"`
}

// cipherHeader records the AES-GCM variant, public nonce, and
// authentication-tag length.
type cipherHeader struct {
	Name    string `json:"name"`
	Nonce   string `json:"nonce"`
	TagBits int    `json:"tagBits"`
}

// operationData holds the checked inputs for one file encryption or decryption.
// Only the header and sealed ciphertext are written to the file.
type operationData struct {
	header   fileHeader
	password []byte
	salt     []byte
	nonce    []byte
	// aad contains the domain and fixed-schema encoding of the public header
	// that both implementations authenticate.
	aad        []byte
	plaintext  []byte
	ciphertext []byte
}

// clearSecrets overwrites the operation's password and plaintext byte slices
// when the operation finishes.
func (data *operationData) clearSecrets() {
	clear(data.password)
	clear(data.plaintext)
}

// makeHeader builds the shared file-format header from the selected pass count
// and this export's fresh salt and nonce.
func makeHeader(iterations uint32, salt, nonce []byte) fileHeader {
	return fileHeader{
		Format: fileFormat, Version: fileVersion,
		KDF:    kdfHeader{"Argon2id", 19, memoryKiB, iterations, 1, base64.RawURLEncoding.EncodeToString(salt)},
		Cipher: cipherHeader{"AES-256-GCM", base64.RawURLEncoding.EncodeToString(nonce), 128},
	}
}

// authenticationData encodes header fields in the agreed order. This lets a
// browser reformat the outer JSON without changing the bytes authenticated by
// GCM.
func authenticationData(header fileHeader) ([]byte, error) {
	encoded, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	return append([]byte(aadDomain), encoded...), nil
}

// encodeFile writes the readable parameters and the sealed key in the browser
// wallet's JSON format.
func encodeFile(header fileHeader, ciphertext []byte) ([]byte, error) {
	file := struct {
		fileHeader
		Ciphertext string `json:"ciphertext"`
	}{header, base64.RawURLEncoding.EncodeToString(ciphertext)}
	encoded, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

// passwordBytes preserves the password's exact UTF-8 bytes and applies the same
// input-length rule as the browser.
func passwordBytes(password string) ([]byte, error) {
	if password == "" || !utf8.ValidString(password) {
		return nil, errors.New("password must be nonempty valid UTF-8")
	}
	// Match the browser's length bound in UTF-16 code units, not UTF-8 bytes.
	units := 0
	for _, character := range password {
		units++
		if character > 0xffff {
			units++
		}
		if units > 1024 {
			return nil, errors.New("password exceeds 1024 UTF-16 code units")
		}
	}
	return []byte(password), nil // Exact bytes: no trimming or normalization.
}

// prepareExport validates the inputs, encodes the private key for encryption,
// and generates a new salt and nonce for this file.
func prepareExport(key *ecdsa.PrivateKey, password string, iterations uint32) (*operationData, error) {
	if iterations < minimumPasses || iterations > maximumPasses {
		return nil, errors.New("Argon2id iterations must be between 3 and 256")
	}
	data := &operationData{}
	var err error
	if data.password, err = passwordBytes(password); err != nil {
		return nil, err
	}
	if data.plaintext, err = encodePrivateKey(key); err != nil {
		data.clearSecrets()
		return nil, err
	}
	data.salt, data.nonce = make([]byte, 16), make([]byte, 12)
	rand.Read(data.salt)
	rand.Read(data.nonce)
	data.header = makeHeader(iterations, data.salt, data.nonce)
	if data.aad, err = authenticationData(data.header); err != nil {
		data.clearSecrets()
		return nil, err
	}
	return data, nil
}

// prepareOpen validates the file and password before the importer runs the
// expensive key derivation.
func prepareOpen(file []byte, password string) (*operationData, error) {
	data, err := parseFile(file)
	if err != nil {
		return nil, err
	}
	data.password, err = passwordBytes(password)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// parseFile checks the public parameters and work bounds, then reconstructs the
// header bytes for GCM authentication.
func parseFile(file []byte) (*operationData, error) {
	if len(file) > maxFileBytes || !utf8.Valid(file) {
		return nil, errInvalidFile
	}
	value, err := decodeUniqueJSON(file)
	if err != nil {
		return nil, errInvalidFile
	}
	outer, ok := exactObject(value, "format", "version", "kdf", "cipher", "ciphertext")
	if !ok {
		return nil, errInvalidFile
	}
	kdf, ok := exactObject(outer["kdf"], "name", "version", "memoryKiB", "iterations", "parallelism", "salt")
	if !ok {
		return nil, errInvalidFile
	}
	cipher, ok := exactObject(outer["cipher"], "name", "nonce", "tagBits")
	if !ok {
		return nil, errInvalidFile
	}
	iterations, ok := integer(kdf["iterations"])
	if !ok || iterations < minimumPasses || iterations > maximumPasses ||
		outer["format"] != fileFormat || !numberEquals(outer["version"], fileVersion) ||
		kdf["name"] != "Argon2id" || !numberEquals(kdf["version"], 19) ||
		!numberEquals(kdf["memoryKiB"], memoryKiB) || !numberEquals(kdf["parallelism"], 1) ||
		cipher["name"] != "AES-256-GCM" || !numberEquals(cipher["tagBits"], 128) {
		return nil, errInvalidFile
	}
	salt, err := decodeBase64(kdf["salt"], 16, 16)
	if err != nil {
		return nil, err
	}
	nonce, err := decodeBase64(cipher["nonce"], 12, 12)
	if err != nil {
		return nil, err
	}
	ciphertext, err := decodeBase64(outer["ciphertext"], 17, 4096)
	if err != nil {
		return nil, err
	}
	header := makeHeader(uint32(iterations), salt, nonce)
	aad, err := authenticationData(header)
	if err != nil {
		return nil, err
	}
	return &operationData{header: header, salt: salt, nonce: nonce, ciphertext: ciphertext, aad: aad}, nil
}

// exactObject accepts a JSON object only when its keys match the supplied field
// names exactly.
func exactObject(value any, names ...string) (map[string]any, bool) {
	object, ok := value.(map[string]any)
	if !ok || len(object) != len(names) {
		return nil, false
	}
	for _, name := range names {
		if _, present := object[name]; !present {
			return nil, false
		}
	}
	return object, true
}

// integer interprets a JSON number using the browser's safe integer range so
// both implementations accept the same parameter spellings.
func integer(value any) (float64, bool) {
	text, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	// JSON.parse uses IEEE-754 numbers, accepting spellings such as 3.0 and 3e0.
	number, err := strconv.ParseFloat(string(text), 64)
	return number, err == nil && !math.IsInf(number, 0) && math.Trunc(number) == number && math.Abs(number) <= 9007199254740991
}

// numberEquals checks that a JSON parameter denotes the required integral
// value.
func numberEquals(value any, wanted float64) bool {
	number, ok := integer(value)
	return ok && number == wanted
}

// decodeBase64 checks canonical unpadded base64url and bounds the decoded
// length before passing bytes to the cipher or key parser.
func decodeBase64(value any, minimum, maximum int) ([]byte, error) {
	text, ok := value.(string)
	if !ok || text == "" || len(text) > (maximum*4+2)/3 {
		return nil, errInvalidFile
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(text)
	if err != nil || len(decoded) < minimum || len(decoded) > maximum || base64.RawURLEncoding.EncodeToString(decoded) != text {
		return nil, errInvalidFile
	}
	return decoded, nil
}

// The outer file rejects duplicate names, including equivalent escaped names.
// Encoding/json alone deliberately accepts duplicates, so inspect its tokens.
func decodeUniqueJSON(input []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	value, err := uniqueValue(decoder)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errInvalidFile
	}
	return value, nil
}

// uniqueValue parses one JSON value recursively and rejects a repeated field
// name at any depth.
func uniqueValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		object := make(map[string]any)
		for decoder.More() {
			nameToken, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			name, ok := nameToken.(string)
			if !ok {
				return nil, errInvalidFile
			}
			if _, duplicate := object[name]; duplicate {
				return nil, errInvalidFile
			}
			object[name], err = uniqueValue(decoder)
			if err != nil {
				return nil, err
			}
		}
		if closing, err := decoder.Token(); err != nil || closing != json.Delim('}') {
			return nil, errInvalidFile
		}
		return object, nil
	case json.Delim('['):
		array := make([]any, 0)
		for decoder.More() {
			value, err := uniqueValue(decoder)
			if err != nil {
				return nil, err
			}
			array = append(array, value)
		}
		if closing, err := decoder.Token(); err != nil || closing != json.Delim(']') {
			return nil, errInvalidFile
		}
		return array, nil
	case json.Delim('}'), json.Delim(']'):
		return nil, errInvalidFile
	default:
		return token, nil
	}
}
