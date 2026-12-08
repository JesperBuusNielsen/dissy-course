# Embedded algorithm notices

The pinned hash-wasm package's `src/argon2.c` states:

```text
Based on Golang's Argon2 implementation from crypto package
Written for hash-wasm by Dani Biró
```

The Go implementation is BSD-licensed. Its license is reproduced below:

```text
Copyright 2009 The Go Authors.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of Google LLC nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

The package's `src/blake2b.c` states that its reference implementation is
Copyright 2012, Samuel Neves <sneves@dei.uc.pt>, modified for hash-wasm by Dani
Biró, and offers CC0 1.0 Universal, the OpenSSL Licence, or Apache 2.0 at the
recipient's choice. The embedded BLAKE2 implementation is used under its
[CC0 1.0 Universal option](https://creativecommons.org/publicdomain/zero/1.0/).
Original BLAKE2 information: https://blake2.net/.

These notices supplement the hash-wasm MIT `LICENSE`; the vendored JavaScript
bundle is unchanged.
