# Password-encrypted browser wallet files

`static/keyfile.js` exports `DissyKeyfile.encrypt(identity, password, options)`
and `DissyKeyfile.decrypt(text, password, options)`. It makes no application/API
requests and never reads or changes IndexedDB. Its only script loads are the
same-origin worker and bundled library. The application controls importing,
replacing, and saving an identity. Payments and owner-authorized reads continue
to use ordinary WebCrypto ECDSA P-384/SHA-384 signatures over original JSON.

An exportable private key is required to create a file. Earlier nonextractable
browser keys cannot be exported; this module never changes or replaces them.
Decrypt returns `{identity: {version: 1, privateKey, publicKey}, address,
parameters}`. The restored signing key is exportable so another encrypted
backup can be made. Import verifies the private/public pair by signing and
checking a random challenge, and computes the account from SHA-256 of the
canonical uncompressed public key. A claimed account is never accepted from a
file. The caller saves a validated result only after its own confirmation flow.

Options are `{seconds: 1 | 3 | 5, onProgress, signal}` for export, and
`{onProgress, signal}` for import. Export returns `{text, parameters, measuredMs,
targetSeconds, capped, minimumLimited}`. The default target is one second;
calibration measures a three-pass run on the current device, then selects a
bounded integer pass count. `measuredMs` reports the actual final derivation.
This is an approximate local performance choice, not a time limit on an
attacker or a promise about another device. The UI should report when the cap
or minimum prevents matching the target. Memory stays at 64 MiB, with one lane
and 3–256 passes. A file calibrated on a fast computer can take longer on a
slower phone; cancellation remains available while deriving. The single lane
is a browser implementation choice; this is
not RFC 9106's complete four-lane recommended profile.

Each operation runs in a new local Web Worker. Argon2's 64 MiB working memory
does not block the page, and `AbortSignal` terminates the worker during a KDF
calculation. The worker is also terminated after completion or error. Owned
password, plaintext, and derived-key byte arrays are cleared where practical.
JavaScript strings, browser crypto internals and WASM garbage collection do not
provide a guarantee of complete memory erasure. The browser and delivered
wallet software remain trusted. The password protects the exported file only;
ordinary local signing is unchanged.

## File format, version 2

The UTF-8 JSON object exposes the format, algorithms and work parameters directly
(salt, nonce and ciphertext below are placeholders):

```json
{
  "format": "dissy-wallet-key",
  "version": 2,
  "kdf": {
    "name": "Argon2id",
    "version": 19,
    "memoryKiB": 65536,
    "iterations": 28,
    "parallelism": 1,
    "salt": "..."
  },
  "cipher": {
    "name": "AES-256-GCM",
    "nonce": "...",
    "tagBits": 128
  },
  "ciphertext": "..."
}
```

Salt, nonce and ciphertext are canonical Base64url strings without padding.
The earlier version-1 `protected` envelope is rejected; no backward compatibility
is intended for these development files. The inner JWK identifies the signing curve. The current wallet accepts P-384 keys.

Argon2id v1.3 (version 19) derives exactly 32 bytes from the password's exact
UTF-8 representation and a fresh random 16-byte salt. Passwords are not trimmed
or Unicode-normalized. Empty strings, malformed UTF-16 and strings over 1024
UTF-16 code units are rejected rather than silently changed. No Argon2 secret
or associated-data input is supplied. The 32-byte output is the AES-256 key;
there is no additional wrapping key or key-derivation layer.

AES-GCM uses a fresh random 12-byte nonce and a 128-bit tag. Both salt and nonce
come from `crypto.getRandomValues`. Its authenticated additional data is the
UTF-8 encoding of the literal `DISSY wallet key file v2`, one zero byte, and
the compact header below, in exactly this field order:

```json
{"format":"dissy-wallet-key","version":2,"kdf":{"name":"Argon2id","version":19,"memoryKiB":65536,"iterations":28,"parallelism":1,"salt":"..."},"cipher":{"name":"AES-256-GCM","nonce":"...","tagBits":128}}
```

The header omits `ciphertext`, which GCM authenticates as its ciphertext. The
encoding contains no whitespace, uses ordinary decimal integer notation and
unescaped ASCII strings. `makeHeader` builds this fixed schema in the specified
order, and `authenticationData` encodes it identically on export and import.
All fields are validated before reconstruction: the format/algorithm constants
must match, numeric parameters must be bounded integers, and the variable byte
fields must use canonical Base64url. This is a small encoding rule for a known
schema, not a general JSON canonicalizer.

Consequently, changing indentation, line endings or object member order does
not change the authentication input. Equivalent JSON escapes also decode to
the same values. Changing an actual parameter is rejected by validation or the
GCM tag. We authenticate the interpreted header values rather than the file's
original surface spelling. Duplicate member names (including escaped duplicates)
are rejected per object in the outer file and its header. Unknown fields,
unsupported versions/algorithms and out-of-bounds resource parameters are
rejected before Argon2 loads.

The encrypted plaintext is a compact private JSON Web Key with exactly the
fields `kty`, `crv`, `x`, `y`, `d`: EC / P-384 with 48-byte base64url coordinates
and private scalar. The `ciphertext` field contains WebCrypto's ciphertext
followed by its 16-byte authentication tag. Neither browser settings nor pending
payments are backed up by this file. There is no plaintext account label.
The authenticated inner JWK uses ordinary JSON parsing (a later duplicate
member replaces an earlier one), then validates its exact fields and key pair.
Both implementations preserve this policy; normal exports contain no duplicates.

Import accepts at most 16 KiB of UTF-8 file data and at most 4096
ciphertext-plus-tag bytes. The only accepted KDF memory
is 65536 KiB, parallelism is exactly 1, and passes are integer 3–256. These bounds
apply before allocating Argon2 memory, including to unauthenticated files.
Authentication failure reveals only that the password is incorrect or the file
changed. A password's strength remains essential: anyone holding this file can
try guesses offline.

This is a DISSY teaching file format built from standard primitives, not an
interchange format standardized by a wallet or password-manager organization.

## Bundled implementation and verification

Argon2 is the pinned `hash-wasm` 4.12.0 Argon2 UMD bundle. Its WASM bytes are
embedded in the JavaScript asset. The worker imports only that local asset;
there is no CDN or other third-party fetch at runtime. See
`static/vendor/hash-wasm-4.12.0/README.md` for source, license and hashes.
AES-GCM and ECDSA use the browser's WebCrypto implementation.

The separate Go [`walletkey`](../walletkey/README.md) package implements this
format for book listings and offline exercises. Its snippets expose native Go
key generation, Argon2id derivation and AES-GCM export/open operations. It is
not the code running in the browser. Interoperability tests exercise both
directions against this actual browser worker. The Go package has no wallet
storage, account switching, payment API or browser integration.

Primary references: [hash-wasm source and API](https://github.com/Daninet/hash-wasm),
[Argon2 parameter selection, RFC 9106](https://www.rfc-editor.org/rfc/rfc9106.html#section-4),
[Web Cryptography AES-GCM](https://www.w3.org/TR/WebCryptoAPI/#aes-gcm).

Run `node --test wallet/keyfile_test.mjs`. The known-answer test uses an
independently generated Go `golang.org/x/crypto/argon2.IDKey` vector:

```go
argon2.IDKey([]byte("DISSY vector password"), []byte("DISSY salt 16byt!"),
    3, 65536, 1, 32)
// 27fa836c48cbfa8acd5e4890c2c6bdbf2bd021a05e3b15e3ce9fa341bd6f232b
```

The tests also check account/signing-key round trips, original payment-byte
signing, password/header/ciphertext tampering, harmless JSON reformatting,
duplicate fields, resource limits before derivation, key-pair mismatch,
nonextractable keys, calibration caps and cancellation.
