# hash-wasm 4.12.0 (Argon2 bundle)

Unmodified `dist/argon2.umd.min.js` and `LICENSE` from the publisher's npm
package `hash-wasm@4.12.0`, vendored on 19 October 2026. MIT licensed; retain
the full license here and the copyright/license notice in the bundle.
`THIRD-PARTY-NOTICES.md` also retains the embedded algorithms' source notices.

Source/API: https://github.com/Daninet/hash-wasm

Pinned package: https://registry.npmjs.org/hash-wasm/-/hash-wasm-4.12.0.tgz

Published tarball integrity, verified before extraction:

```text
sha512-+/2B2rYLb48I/evdOIhP+K/DD2ca2fgBjp6O+GBEnCDk2e4rpeXIK8GvIyRPjTezgmWn9gmKwkQjjx6BtqDHVQ==
```

Vendored-file SHA-256:

```text
dcec617a2e1b700fa132d1583a186cb70611113395e869f2dd6cc82b415d3094  argon2.umd.min.js
c14dea172f72f2714284a0ac2ab1b00b5352a01409d58255a46227ffc541debd  LICENSE
```

The bundle embeds its WASM; no separate remote binary or CDN is loaded. DISSY
uses only Argon2id v19 with fixed bounded memory/parallelism and a 32-byte
binary output. Password validation, parameter bounds, encryption, file parsing
and key-pair checks belong to `../../keyfile.js`. Keep the bundle unchanged
when updating; verify a new pinned package and rerun the independent Go vector
and complete key-file tests.
