// Test-only adapter around the actual browser worker, using Node WebCrypto.
// No browser profile, persistent storage, or network connection is opened.
import assert from "node:assert/strict";
import {webcrypto} from "node:crypto";
import {readFile} from "node:fs/promises";
import {performance} from "node:perf_hooks";
import {fileURLToPath} from "node:url";
import vm from "node:vm";

const root = new URL("../../", import.meta.url);
const keyURL = new URL("wallet/static/keyfile.js", root);
const vendorURL = new URL("wallet/static/vendor/hash-wasm-4.12.0/argon2.umd.min.js", root);
const source = await readFile(keyURL, "utf8");
const vendor = await readFile(vendorURL, "utf8");
let input = "";
for await (const chunk of process.stdin) input += chunk;
const request = JSON.parse(input);

async function worker(request) {
  let answer, closed = false;
  const sandbox = vm.createContext({crypto: webcrypto, TextEncoder, TextDecoder, URL, performance,
    WebAssembly, Uint8Array, Uint32Array, Int32Array, ArrayBuffer, DataView,
    btoa: value => Buffer.from(value, "binary").toString("base64"),
    atob: value => Buffer.from(value, "base64").toString("binary")});
  sandbox.self = {location: {href: keyURL.href},
    postMessage(message) { if (message.kind !== "progress") answer = structuredClone(message); },
    close() { closed = true; }};
  sandbox.importScripts = url => {
    assert.equal(url, vendorURL.href);
    vm.runInContext(vendor, sandbox, {filename: fileURLToPath(vendorURL)});
  };
  vm.runInContext(source, sandbox, {filename: fileURLToPath(keyURL)});
  await sandbox.self.onmessage({data: structuredClone(request)});
  assert.ok(closed);
  if (answer?.kind === "error") throw new Error(answer.message);
  assert.equal(answer?.kind, "result");
  return answer.result;
}

const opened = await worker({operation: "decrypt", text: request.file, password: request.password});
const openedJWK = await webcrypto.subtle.exportKey("jwk", opened.identity.privateKey);
for (const field of ["kty", "crv", "x", "y", "d"]) assert.equal(openedJWK[field], request.jwk[field]);
const publicKey = await webcrypto.subtle.importKey("raw", Buffer.from(opened.identity.publicKey, "hex"),
  {name: "ECDSA", namedCurve: "P-384"}, false, ["verify"]);
const probe = webcrypto.getRandomValues(new Uint8Array(32));
const signature = await webcrypto.subtle.sign({name: "ECDSA", hash: "SHA-384"}, opened.identity.privateKey, probe);
assert.equal(await webcrypto.subtle.verify({name: "ECDSA", hash: "SHA-384"}, publicKey, signature, probe), true);

// Exercise the other direction with a fresh browser-generated key and the
// normal calibrated export, rather than constructing a replacement JS codec.
const pair = await webcrypto.subtle.generateKey({name: "ECDSA", namedCurve: "P-384"}, true, ["sign", "verify"]);
const identity = {version: 1, privateKey: pair.privateKey,
  publicKey: Buffer.from(await webcrypto.subtle.exportKey("raw", pair.publicKey)).toString("hex")};
const exported = await worker({operation: "encrypt", identity, password: request.password, seconds: 1});
const browserJWK = await webcrypto.subtle.exportKey("jwk", pair.privateKey);
process.stdout.write(JSON.stringify({file: exported.text,
  jwk: Object.fromEntries(["kty", "crv", "x", "y", "d"].map(name => [name, browserJWK[name]]))}));
