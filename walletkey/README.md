# Wallet key files in Go

This small native Go package implements the browser wallet's
[version-2 backup format](../wallet/KEYFILE.md) for book examples and offline
exercises. It is an independent implementation of that format, not the code
running in the browser.

```go
func Generate() (*ecdsa.PrivateKey, error)
func Export(key *ecdsa.PrivateKey, password string, iterations uint32) ([]byte, error)
func Open(file []byte, password string) (*ecdsa.PrivateKey, error)
```

`Generate` creates a fresh P-384 signing key. `Export` returns JSON containing
the encrypted private JWK and the readable, authenticated parameters. Choose
an explicit Argon2id pass count from 3 to 256; memory is 64 MiB, parallelism is
one, and the derived AES key is 32 bytes. The pass count describes work, not
seconds on every computer. The browser has a separate calibration interface.

`Open` authenticates the file before interpreting its plaintext, then checks
that the private scalar and public coordinates form a valid P-384 key pair.
On failure it returns a nil key and an error. In the PIN exercise, `err == nil`
is the success condition. It never writes files, contacts a server, or changes
a browser wallet. Passwords keep their exact UTF-8 bytes; whitespace and Unicode
normalization are not changed.

The book snippets `WalletKeyGenerate`, `WalletKeyDerive`, `WalletKeyExport`, and
`WalletKeyOpen` expose the native cryptographic calls. Parsing, fixed-schema
header encoding, resource bounds, and JWK details are in named helpers. Native
Go code uses `crypto/rand`, `golang.org/x/crypto/argon2`, `crypto/aes`, and
`crypto/cipher`; no cryptographic primitive is implemented here.

## Why the browser keeps its own implementation

Go can be compiled to WebAssembly, and the quiz certificates already use that
approach. We deliberately keep the wallet's existing WebCrypto implementation.
The current Go AES implementation selects a generic software path under
`js/wasm`, rather than its native hardware-assisted path. Go documents that
the generic AES implementation is not constant-time. This is a statement about
that implementation and target, not about all WebAssembly or all native Go
machines. See the [Go AES documentation](https://pkg.go.dev/crypto/aes).

The browser continues to use its cryptographic API for AES-GCM and P-384, and
the existing local Argon2 WASM library. The two versions share a file format
and are checked against one another. This teaching code has not undergone
an independent security review; clearing owned buffers is not a guarantee of
complete memory erasure.

## Checks and exercise

Run the Go tests with `go test ./walletkey`. Interoperability tests also run
the actual browser keyfile worker and pinned Argon2 library under Node. Set
`DISSY_KEYFILE_NODE` to its executable if `node` is not on `PATH`; those tests
are skipped when Node is unavailable. This checks the format and code paths,
not phone-browser performance or UI behavior.

The [PIN exercise](../examples/key-management/WALLET-PIN.md) uses the exact
two-digit and four-digit practice files created by the browser implementation.
Both are tested with this Go reader. No wallet integration, payment client,
password prompt, or persistent native state is part of this package.
