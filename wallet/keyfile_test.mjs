import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { webcrypto } from "node:crypto";
import test from "node:test";
import vm from "node:vm";

const source = await readFile(new URL("./static/keyfile.js", import.meta.url), "utf8");
const vendorURL = new URL("./static/vendor/hash-wasm-4.12.0/argon2.umd.min.js", import.meta.url);
const vendor = await readFile(vendorURL, "utf8");
const keyURL = new URL("./static/keyfile.js", import.meta.url).href;
const b64 = bytes => Buffer.from(bytes).toString("base64url");
const unb64 = text => Buffer.from(text, "base64url");
const PASSWORD = " secret\u00e9 🔑  ";
const pair = await webcrypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-384" }, true, ["sign", "verify"]);
const publicBytes = new Uint8Array(await webcrypto.subtle.exportKey("raw", pair.publicKey));
const identity = { version: 1, privateKey: pair.privateKey, publicKey: Buffer.from(publicBytes).toString("hex") };
const address = Buffer.from(await webcrypto.subtle.digest("SHA-256", publicBytes)).toString("hex");
let encrypted;

function context(extra = {}) {
  return vm.createContext({ crypto: webcrypto, TextEncoder, TextDecoder, URL, performance,
    WebAssembly, Uint8Array, Uint32Array, Int32Array, ArrayBuffer, DataView, Buffer,
    btoa: value => Buffer.from(value, "binary").toString("base64"),
    atob: value => Buffer.from(value, "base64").toString("binary"), ...extra });
}

// Runs the actual worker branch with the actual pinned Argon2 implementation.
// Structured cloning follows the browser boundary; no network fetch is present.
async function worker(request, { clock, observe } = {}) {
  const progress = [];
  let answer, closed = false, imports = 0;
  const sandbox = context(clock ? { performance: { now: clock } } : {});
  sandbox.self = { location: { href: keyURL },
    postMessage(message) { const copy = structuredClone(message); if (copy.kind === "progress") progress.push(copy); else answer = copy; },
    close() { closed = true; } };
  sandbox.importScripts = url => { assert.equal(url, vendorURL.href); imports++; vm.runInContext(vendor, sandbox); };
  vm.runInContext(source, sandbox);
  await sandbox.self.onmessage({ data: structuredClone(request) });
  assert.ok(closed, "the worker releases its lifetime after an operation");
  observe?.({ progress, imports });
  if (answer.kind === "error") throw new Error(answer.message);
  return answer.result;
}

function header(text, mutate) {
  const file = JSON.parse(text);
  mutate(file);
  return JSON.stringify(file);
}

async function fileForJWK(jwk) {
  const sandbox = context();
  vm.runInContext(vendor, sandbox);
  const salt = webcrypto.getRandomValues(new Uint8Array(16));
  const nonce = webcrypto.getRandomValues(new Uint8Array(12));
  const header = { format: "dissy-wallet-key", version: 2,
    kdf: { name: "Argon2id", version: 19, memoryKiB: 65536, iterations: 3, parallelism: 1, salt: b64(salt) },
    cipher: { name: "AES-256-GCM", nonce: b64(nonce), tagBits: 128 } };
  const key = await sandbox.hashwasm.argon2id({ password: new TextEncoder().encode(PASSWORD), salt,
    parallelism: 1, iterations: 3, memorySize: 65536, hashLength: 32, outputType: "binary" });
  const aes = await webcrypto.subtle.importKey("raw", key, "AES-GCM", false, ["encrypt"]);
  const ciphertext = await webcrypto.subtle.encrypt({ name: "AES-GCM", iv: nonce, tagLength: 128,
    additionalData: new TextEncoder().encode("DISSY wallet key file v2\0" + JSON.stringify(header)) }, aes,
  new TextEncoder().encode(JSON.stringify(jwk)));
  key.fill(0);
  return JSON.stringify({ ...header, ciphertext: b64(ciphertext) });
}

test("bundled Argon2id agrees with an independent Go x/crypto reference vector", async () => {
  const sandbox = context();
  vm.runInContext(vendor, sandbox);
  const result = await sandbox.hashwasm.argon2id({ password: new TextEncoder().encode("DISSY vector password"),
    salt: new TextEncoder().encode("DISSY salt 16byt!"), parallelism: 1, iterations: 3, memorySize: 65536, hashLength: 32, outputType: "hex" });
  // Generated independently using golang.org/x/crypto/argon2.IDKey; see KEYFILE.md.
  assert.equal(result, "27fa836c48cbfa8acd5e4890c2c6bdbf2bd021a05e3b15e3ce9fa341bd6f232b");
});

test("encrypted export/import keeps the exact signing key and account, with fixed bounded parameters", async () => {
  encrypted = await worker({ operation: "encrypt", identity, password: PASSWORD, seconds: 1 });
  const file = JSON.parse(encrypted.text);
  assert.deepEqual(Object.keys(file).sort(), ["cipher", "ciphertext", "format", "kdf", "version"]);
  assert.equal(file.format, "dissy-wallet-key");
  assert.equal(file.version, 2);
  assert.deepEqual(file.kdf, { name: "Argon2id", version: 19, memoryKiB: 65536,
    iterations: encrypted.parameters.iterations, parallelism: 1, salt: file.kdf.salt });
  assert.equal(unb64(file.kdf.salt).length, 16);
  assert.deepEqual(file.cipher, { name: "AES-256-GCM", nonce: file.cipher.nonce, tagBits: 128 });
  assert.equal(unb64(file.cipher.nonce).length, 12);
  assert.ok(!encrypted.text.includes(identity.publicKey), "public key is inside the encrypted payload");
  assert.equal(encrypted.parameters.memoryKiB, 65536);
  assert.equal(encrypted.parameters.parallelism, 1);
  assert.ok(encrypted.parameters.iterations >= 3 && encrypted.parameters.iterations <= 256);
  assert.ok(encrypted.measuredMs > 0);
  const opened = await worker({ operation: "decrypt", text: encrypted.text, password: PASSWORD });
  assert.equal(opened.address, address);
  assert.equal(opened.identity.version, 1);
  assert.equal(opened.identity.publicKey, identity.publicKey);
  assert.equal(opened.identity.privateKey.extractable, true);
  const original = await webcrypto.subtle.exportKey("jwk", identity.privateKey);
  const restored = await webcrypto.subtle.exportKey("jwk", opened.identity.privateKey);
  assert.deepEqual(restored, original);
  const message = new TextEncoder().encode('Original JSON payment bytes {"amount":7}');
  const signature = await webcrypto.subtle.sign({ name: "ECDSA", hash: "SHA-384" }, opened.identity.privateKey, message);
  assert.equal(await webcrypto.subtle.verify({ name: "ECDSA", hash: "SHA-384" }, pair.publicKey, signature, message), true);
});

test("wrong password, altered authenticated header, ciphertext and tag fail closed", async () => {
  for (const password of ["wrong password", PASSWORD.trim(), PASSWORD.normalize("NFD")]) {
    await assert.rejects(worker({ operation: "decrypt", text: encrypted.text, password }), /incorrect or.*changed/);
  }
  const mutations = [
    header(encrypted.text, h => { h.kdf.salt = b64(new Uint8Array(16)); }),
    header(encrypted.text, h => { h.cipher.nonce = b64(new Uint8Array(12)); }),
    header(encrypted.text, h => { h.kdf.iterations = h.kdf.iterations === 3 ? 4 : h.kdf.iterations - 1; }),
  ];
  for (const position of [0, -1]) {
    const file = JSON.parse(encrypted.text), bytes = unb64(file.ciphertext);
    bytes[position < 0 ? bytes.length - 1 : position] ^= 1;
    file.ciphertext = b64(bytes); mutations.push(JSON.stringify(file));
  }
  for (const text of mutations) await assert.rejects(worker({ operation: "decrypt", text, password: PASSWORD }), /incorrect or.*changed/);
});

test("unsupported versions, excessive KDF parameters and malformed inputs are rejected before Argon2 loads", async () => {
  const mutations = [
    h => { h.version = 1; }, h => { h.format = "different-wallet-key"; },
    h => { h.kdf.name = "Argon2i"; }, h => { h.kdf.version = 16; },
    h => { h.kdf.memoryKiB = 2 ** 31; }, h => { h.kdf.iterations = 257; },
    h => { h.kdf.iterations = 2; }, h => { h.kdf.iterations = 3.5; }, h => { h.kdf.parallelism = 32; },
    h => { h.extra = true; }, h => { h.kdf.extra = true; }, h => { h.cipher.extra = true; },
    h => { h.cipher.tagBits = 32; }, h => { h.cipher.name = "AES-CBC"; },
    h => { h.kdf.salt = "a"; }, h => { h.cipher.nonce += "="; },
  ];
  const malformed = ["x".repeat(16385), "{}", '{"protected":null,"ciphertext":null}', ...mutations.map(change => header(encrypted.text, change))];
  for (const text of malformed) {
    await assert.rejects(worker({ operation: "decrypt", text, password: PASSWORD }, {
      observe: ({ imports }) => assert.equal(imports, 0),
    }), /not a supported/);
  }
});

test("nonexportable or mismatched existing identities never enter derivation", async () => {
  const locked = await webcrypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-384" }, false, ["sign", "verify"]);
  await assert.rejects(worker({ operation: "encrypt", identity: { ...identity, privateKey: locked.privateKey }, password: PASSWORD, seconds: 1 }, {
    observe: ({ imports }) => assert.equal(imports, 0),
  }), /cannot be exported/);
  const other = await webcrypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-384" }, true, ["sign", "verify"]);
  await assert.rejects(worker({ operation: "encrypt", identity: { ...identity, privateKey: other.privateKey }, password: PASSWORD, seconds: 1 }, {
    observe: ({ imports }) => assert.equal(imports, 0),
  }), /do not match/);
});

test("authenticated plaintext still rejects malformed, public-only, wrong-curve and mismatched private keys", async () => {
  const source = await webcrypto.subtle.exportKey("jwk", identity.privateKey);
  const valid = { kty: "EC", crv: "P-384", x: source.x, y: source.y, d: source.d };
  const other = await webcrypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-384" }, true, ["sign", "verify"]);
  const otherJWK = await webcrypto.subtle.exportKey("jwk", other.privateKey);
  const malformed = [
    { ...valid, kty: "RSA" }, { ...valid, crv: "P-256" },
    { kty: valid.kty, crv: valid.crv, x: valid.x, y: valid.y },
    { ...valid, x: b64(new Uint8Array(47)) }, { ...valid, y: b64(new Uint8Array(49)) },
    { ...valid, d: b64(new Uint8Array(47)) }, { ...valid, d: otherJWK.d },
    { ...valid, account: address },
  ];
  for (const jwk of malformed) {
    await assert.rejects(worker({ operation: "decrypt", text: await fileForJWK(jwk), password: PASSWORD }));
  }
});

test("formatting, object field order, line endings and equivalent string escapes do not change authentication", async () => {
  const file = JSON.parse(encrypted.text);
  const reverseFields = value => value !== null && typeof value === "object"
    ? Object.fromEntries(Object.entries(value).reverse().map(([key, item]) => [key, reverseFields(item)]))
    : value;
  const reformatted = [
    " \n\t" + JSON.stringify(file, null, 4) + "\n\t ",
    JSON.stringify(reverseFields(file), null, 2).replaceAll("\n", "\r\n"),
    JSON.stringify(file).replace('"format"', '"\\u0066ormat"').replace('"Argon2id"', '"\\u0041rgon2id"'),
  ];
  for (const text of reformatted) {
    const opened = await worker({ operation: "decrypt", text, password: PASSWORD });
    assert.equal(opened.address, address);
    assert.equal(opened.identity.publicKey, identity.publicKey);
  }
});

test("the documented fixed header encoding authenticates an independently constructed file", async () => {
  const source = await webcrypto.subtle.exportKey("jwk", identity.privateKey);
  const text = await fileForJWK({ kty: "EC", crv: "P-384", x: source.x, y: source.y, d: source.d });
  const opened = await worker({ operation: "decrypt", text, password: PASSWORD });
  assert.equal(opened.address, address);
  assert.equal(opened.identity.publicKey, identity.publicKey);
});

test("duplicate fields at every header level, including escaped names, fail before derivation", async () => {
  const text = JSON.stringify(JSON.parse(encrypted.text));
  const duplicated = [
    text.replace('"format":', '"format":"dissy-wallet-key","format":'),
    text.replace('"version":19', '"version":19,"version":19'),
    text.replace('"tagBits":128', '"tagBits":128,"tagBits":128'),
    text.replace('"format":', '"\\u0066ormat":"dissy-wallet-key","format":'),
    text.replace('"iterations":', '"\\u0069terations":3,"iterations":'),
    text.replace('"nonce":', '"\\u006eonce":"AAAAAAAAAAAAAAAA","nonce":'),
    text.replace('"ciphertext":', '"ciphertext":"AAAA","ciphertext":'),
  ];
  for (const text of duplicated) {
    await assert.rejects(worker({ operation: "decrypt", text, password: PASSWORD }, { observe: ({ imports }) => assert.equal(imports, 0) }), /not a supported/);
  }
});

test("the previous encoded protected-header format is explicitly unsupported", async () => {
  const { ciphertext, ...fields } = JSON.parse(encrypted.text);
  fields.version = 1;
  const text = JSON.stringify({ protected: b64(JSON.stringify(fields)), ciphertext });
  await assert.rejects(worker({ operation: "decrypt", text, password: PASSWORD }, {
    observe: ({ imports }) => assert.equal(imports, 0),
  }), /not a supported/);
});

test("calibration reports a hard upper cap honestly", async () => {
  let tick = 0;
  const result = await worker({ operation: "encrypt", identity, password: PASSWORD, seconds: 5 }, { clock: () => ++tick });
  assert.equal(result.parameters.iterations, 256);
  assert.equal(result.capped, true);
  assert.equal(result.targetSeconds, 5);
});

test("calibration keeps the minimum and reports the actual work and progress", async () => {
  let tick = 0;
  let stages;
  const result = await worker({ operation: "encrypt", identity, password: PASSWORD, seconds: 1 }, {
    clock: () => { tick += 5000; return tick; },
    observe: ({ progress }) => { stages = progress; },
  });
  assert.equal(result.parameters.iterations, 3);
  assert.equal(result.minimumLimited, true);
  assert.equal(result.capped, false);
  assert.equal(result.targetSeconds, 1);
  assert.equal(result.measuredMs, 5000);
  assert.deepEqual(stages.map(stage => stage.stage), ["calibrating", "deriving", "encrypting"]);
  assert.equal(stages[1].iterations, 3);
  assert.equal(stages[1].memoryKiB, 65536);
  const opened = await worker({ operation: "decrypt", text: result.text, password: PASSWORD });
  assert.equal(opened.address, address);
});

test("main-thread import preflight rejects resources without constructing a worker", async () => {
  const sandbox = context({ document: { currentScript: { src: keyURL } }, Worker: class { constructor() { assert.fail("worker must not start"); } } });
  vm.runInContext(source, sandbox);
  await assert.rejects(sandbox.DissyKeyfile.decrypt(header(encrypted.text, h => { h.kdf.memoryKiB = 2 ** 30; }), PASSWORD), /not a supported/);
  await assert.rejects(sandbox.DissyKeyfile.decrypt(header(encrypted.text, h => { h.kdf.iterations = 257; }), PASSWORD), /not a supported/);
  await assert.rejects(sandbox.DissyKeyfile.encrypt(identity, "\ud800"), /invalid Unicode/);
  await assert.rejects(sandbox.DissyKeyfile.encrypt(identity, ""), /nonempty password/);
});

test("AbortSignal terminates an in-progress derivation worker and rejects without a result", async () => {
  let instance;
  class Worker {
    constructor(url) { assert.equal(url, keyURL); instance = this; }
    postMessage(request) { this.request = request; }
    terminate() { this.terminated = true; }
  }
  const sandbox = context({ document: { currentScript: { src: keyURL } }, Worker, DOMException });
  vm.runInContext(source, sandbox);
  const controller = new AbortController();
  const pending = sandbox.DissyKeyfile.decrypt(encrypted.text, PASSWORD, { signal: controller.signal });
  assert.equal(instance.request.operation, "decrypt");
  controller.abort();
  await assert.rejects(pending, error => error.name === "AbortError");
  assert.equal(instance.terminated, true);
  instance = undefined;
  await assert.rejects(sandbox.DissyKeyfile.encrypt(identity, PASSWORD, { signal: controller.signal }), error => error.name === "AbortError");
  assert.equal(instance, undefined);
});
