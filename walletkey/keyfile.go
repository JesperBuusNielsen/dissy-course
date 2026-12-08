// Package walletkey creates and opens the teaching wallet's password-encrypted
// key files. It is a native Go implementation of the browser's file format,
// without browser storage, payment operations, or password guessing loops.
package walletkey

// DISSYF NAMEDPATH WALLETKEYFILE

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"

	"golang.org/x/crypto/argon2"
)

const (
	memoryKiB     = 65536
	minimumPasses = 3
	maximumPasses = 256
)

var (
	errInvalidFile = errors.New("unsupported wallet key file")
	errInvalidKey  = errors.New("invalid P-384 private/public key pair")
	errOpen        = errors.New("incorrect password or altered wallet key file")
)

// Generate creates a fresh signing key, without saving it anywhere.
// DISSYF SNIPPET WalletKeyGenerate BEGIN
func Generate() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
}

// DISSYF SNIPPET WalletKeyGenerate END

// derive spends the chosen number of Argon2id passes to turn a password and a
// file-specific salt into an AES key.
// DISSYF SNIPPET WalletKeyDerive BEGIN
func derive(password, salt []byte, iterations uint32) []byte {
	// Argon2id: 64 MiB, one lane, and a 32-byte AES-256 key.
	return argon2.IDKey(password, salt, iterations, memoryKiB, 1, 32)
}

// DISSYF SNIPPET WalletKeyDerive END

// Export encrypts key under password using an explicit number of Argon2id
// passes (3–256). Passes specify work, not a number of seconds.
// DISSYF SNIPPET WalletKeyExport BEGIN
func Export(key *ecdsa.PrivateKey, password string, iterations uint32) ([]byte, error) {
	data, err := prepareExport(key, password, iterations)
	if err != nil {
		return nil, err
	}
	defer data.clearSecrets()
	keyBytes := derive(data.password, data.salt, iterations)
	defer clear(keyBytes)
	block, err := aes.NewCipher(keyBytes)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ciphertext := gcm.Seal(nil, data.nonce, data.plaintext, data.aad)
	return encodeFile(data.header, ciphertext)
}

// DISSYF SNIPPET WalletKeyExport END

// Open authenticates, decrypts, and validates a key file. An error always
// returns a nil key; callers can test a password with err == nil.
// DISSYF SNIPPET WalletKeyOpen BEGIN
func Open(file []byte, password string) (*ecdsa.PrivateKey, error) {
	data, err := prepareOpen(file, password) // Bounds checked before Argon2.
	if err != nil {
		return nil, err
	}
	defer data.clearSecrets()
	keyBytes := derive(data.password, data.salt, data.header.KDF.Iterations)
	defer clear(keyBytes)
	block, err := aes.NewCipher(keyBytes)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plaintext, err := gcm.Open(nil, data.nonce, data.ciphertext, data.aad)
	if err != nil {
		return nil, errOpen
	}
	defer clear(plaintext)
	return decodePrivateKey(plaintext)
}

// DISSYF SNIPPET WalletKeyOpen END
