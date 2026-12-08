# Wallet PIN practice files

The Week 14 Activity Sheet on Brightspace specifies **Recovering a Wallet
Key**. This reference identifies the practice data and the Go API it uses.

These files contain fresh practice keys, encrypted by the same export code as
the DISSY wallet. They are not keys for real funds or another person's account.

- [Two-digit warm-up](wallet-pin-warmup.json).
- [Four-digit practice file](wallet-pin.json).

Each PIN contains exactly the stated number of decimal digits; leading zeroes
are permitted. Both files use the normal one-second browser export calibration.
The actual cost per guess depends on the computer and implementation.

The JSON file records the algorithms and their parameters. The native Go
[`walletkey` package](../../walletkey/README.md) provides
`Open(file, password)`, which returns a private key and an error. A successful
guess has `err == nil`: the file has authenticated and its decrypted key has
passed validation.

The Go implementation and [the browser wallet](../../wallet/static/keyfile.js)
use the same [file format](../../wallet/KEYFILE.md). The exercise files were
created by the browser implementation. The Go package reads the file locally;
it does not contact a bank or replace a key in browser storage.
