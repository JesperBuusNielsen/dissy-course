/* Password-encrypted wallet files. No network or local-storage access.
 * The same local script runs each operation in a fresh, cancellable Worker. */
(() => {
  "use strict";
  const workerContext = typeof importScripts === "function" && typeof document === "undefined";
  const scriptURL = workerContext ? self.location.href : document.currentScript?.src;
  const encoder = new TextEncoder();
  const decoder = new TextDecoder("utf-8", { fatal: true });
  const DOMAIN = "DISSY wallet key file v2\u0000";
  const FORMAT = "dissy-wallet-key";
  const MEMORY_KIB = 65536, MIN_PASSES = 3, MAX_PASSES = 256;
  const MAX_FILE_BYTES = 16384;
  const invalid = () => new Error("This is not a supported DISSY wallet key file.");

  function exactKeys(value, names) {
    return value !== null && typeof value === "object" && !Array.isArray(value) &&
      Object.keys(value).sort().join(",") === [...names].sort().join(",");
  }
  function parseUniqueJSON(text) {
    const value = JSON.parse(text);
    // JSON.parse checks the grammar but would silently keep the last duplicate.
    // On valid JSON, a string followed by ':' is an object member name. Keep
    // strings whole so punctuation inside them cannot change the nesting.
    const tokens = text.match(/"(?:\\.|[^"\\])*"|[{}\[\]:]/g) || [];
    const objects = [];
    for (let index = 0; index < tokens.length; index++) {
      const token = tokens[index];
      if (token === "{") objects.push(new Set());
      else if (token === "[") objects.push(null);
      else if (token === "}" || token === "]") objects.pop();
      else if (token.startsWith('"') && tokens[index + 1] === ":") {
        const name = JSON.parse(token), names = objects[objects.length - 1];
        if (names.has(name)) throw invalid();
        names.add(name);
      }
    }
    return value;
  }
  function base64url(bytes) {
    let text = "";
    for (const byte of bytes) text += String.fromCharCode(byte);
    return btoa(text).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }
  function decode64(value, min, max = min) {
    if (typeof value !== "string" || !/^[A-Za-z0-9_-]+$/.test(value) || value.length > Math.ceil(max * 4 / 3)) throw invalid();
    let bytes;
    try {
      const padded = value.replace(/-/g, "+").replace(/_/g, "/") + "=".repeat((4 - value.length % 4) % 4);
      bytes = Uint8Array.from(atob(padded), character => character.charCodeAt(0));
    } catch { throw invalid(); }
    if (bytes.length < min || bytes.length > max || base64url(bytes) !== value) throw invalid();
    return bytes;
  }
  function passwordBytes(password) {
    if (typeof password !== "string" || password.length === 0 || password.length > 1024) throw new Error("Use a nonempty password of at most 1024 characters.");
    for (let index = 0; index < password.length; index++) {
      const code = password.charCodeAt(index);
      if (code >= 0xd800 && code <= 0xdbff) {
        const next = password.charCodeAt(++index);
        if (!(next >= 0xdc00 && next <= 0xdfff)) throw new Error("The password contains invalid Unicode.");
      } else if (code >= 0xdc00 && code <= 0xdfff) throw new Error("The password contains invalid Unicode.");
    }
    // Exact UTF-8: whitespace and Unicode normalization are never changed.
    return encoder.encode(password);
  }
  function makeHeader(iterations, salt, nonce) {
    return { format: FORMAT, version: 2,
      kdf: { name: "Argon2id", version: 19, memoryKiB: MEMORY_KIB, iterations, parallelism: 1, salt },
      cipher: { name: "AES-256-GCM", nonce, tagBits: 128 } };
  }
  function authenticationData(header) {
    // A small, fixed-schema encoding, shared by export and import. The file
    // itself can be pretty-printed or reordered without changing these bytes.
    return encoder.encode(DOMAIN + JSON.stringify(header));
  }
  function parseFile(text) {
    if (typeof text !== "string" || text.length > MAX_FILE_BYTES || encoder.encode(text).length > MAX_FILE_BYTES) throw invalid();
    let file;
    try {
      file = parseUniqueJSON(text);
    } catch { throw invalid(); }
    if (!exactKeys(file, ["format", "version", "kdf", "cipher", "ciphertext"]) ||
        !exactKeys(file.kdf, ["name", "version", "memoryKiB", "iterations", "parallelism", "salt"]) ||
        !exactKeys(file.cipher, ["name", "nonce", "tagBits"])) throw invalid();
    const { kdf, cipher } = file;
    // Validate bounded resource requests BEFORE loading/starting Argon2.
    if (file.format !== FORMAT || file.version !== 2 || kdf.name !== "Argon2id" || kdf.version !== 19 ||
        kdf.memoryKiB !== MEMORY_KIB || kdf.parallelism !== 1 || !Number.isSafeInteger(kdf.iterations) ||
        kdf.iterations < MIN_PASSES || kdf.iterations > MAX_PASSES || cipher.name !== "AES-256-GCM" || cipher.tagBits !== 128) throw invalid();
    const salt = decode64(kdf.salt, 16), nonce = decode64(cipher.nonce, 12);
    // Every field above is validated. Rebuild ONLY this known schema, in a
    // defined order, instead of trusting the file's spelling or member order.
    const header = makeHeader(kdf.iterations, kdf.salt, cipher.nonce);
    return { header, salt, nonce, ciphertext: decode64(file.ciphertext, 17, 4096),
      aad: authenticationData(header) };
  }
  function parameters(header) {
    return { memoryKiB: header.kdf.memoryKiB, iterations: header.kdf.iterations, parallelism: header.kdf.parallelism, version: header.kdf.version };
  }
  function hex(bytes) { return Array.from(bytes, value => value.toString(16).padStart(2, "0")).join(""); }
  function publicBytes(value) {
    if (typeof value !== "string" || !/^04[0-9a-f]{192}$/.test(value)) throw new Error("The wallet public key is not a P-384 key.");
    return Uint8Array.from(value.match(/../g), pair => parseInt(pair, 16));
  }
  async function checkPair(privateKey, raw) {
    if (!privateKey || privateKey.type !== "private" || privateKey.algorithm?.name !== "ECDSA" ||
        privateKey.algorithm?.namedCurve !== "P-384" || privateKey.usages.length !== 1 || privateKey.usages[0] !== "sign") throw new Error("The wallet signing key is not a P-384 key.");
    const publicKey = await crypto.subtle.importKey("raw", raw, { name: "ECDSA", namedCurve: "P-384" }, false, ["verify"]);
    const probe = crypto.getRandomValues(new Uint8Array(32));
    const signature = await crypto.subtle.sign({ name: "ECDSA", hash: "SHA-384" }, privateKey, probe);
    if (!await crypto.subtle.verify({ name: "ECDSA", hash: "SHA-384" }, publicKey, signature, probe)) throw new Error("The private and public keys in this file do not match.");
    return hex(new Uint8Array(await crypto.subtle.digest("SHA-256", raw)));
  }
  function compactJWK(jwk) {
    if (!jwk || jwk.kty !== "EC" || jwk.crv !== "P-384") throw invalid();
    decode64(jwk.x, 48); decode64(jwk.y, 48); decode64(jwk.d, 48);
    return { kty: "EC", crv: "P-384", x: jwk.x, y: jwk.y, d: jwk.d };
  }
  async function importIdentity(bytes) {
    let jwk;
    try { jwk = JSON.parse(decoder.decode(bytes)); } catch { throw invalid(); }
    if (!exactKeys(jwk, ["kty", "crv", "x", "y", "d"])) throw invalid();
    jwk = compactJWK(jwk);
    const raw = new Uint8Array(97);
    raw[0] = 4; raw.set(decode64(jwk.x, 48), 1); raw.set(decode64(jwk.y, 48), 49);
    const privateKey = await crypto.subtle.importKey("jwk", jwk, { name: "ECDSA", namedCurve: "P-384" }, true, ["sign"]);
    const address = await checkPair(privateKey, raw);
    return { identity: { version: 1, privateKey, publicKey: hex(raw) }, address };
  }

  if (workerContext) {
    let libraryLoaded = false;
    async function derive(password, salt, iterations) {
      if (!libraryLoaded) {
        importScripts(new URL("vendor/hash-wasm-4.12.0/argon2.umd.min.js", scriptURL).href);
        libraryLoaded = true;
      }
      return hashwasm.argon2id({ password, salt, parallelism: 1, iterations, memorySize: MEMORY_KIB, hashLength: 32, outputType: "binary" });
    }
    const progress = (stage, extra = {}) => self.postMessage({ kind: "progress", stage, ...extra });
    async function encrypt(identity, password, seconds) {
      if (![1, 3, 5].includes(seconds)) throw new Error("Choose an approximate unlock time of 1, 3, or 5 seconds.");
      if (!identity?.privateKey?.extractable) throw new Error("This browser key cannot be exported. It has not been changed.");
      const raw = publicBytes(identity.publicKey);
      await checkPair(identity.privateKey, raw);
      const jwk = compactJWK(await crypto.subtle.exportKey("jwk", identity.privateKey));
      const plaintext = encoder.encode(JSON.stringify(jwk));
      const passwordData = passwordBytes(password);
      let keyBytes;
      try {
        progress("calibrating");
        const start = performance.now();
        const trial = await derive(encoder.encode("DISSY public calibration input"), crypto.getRandomValues(new Uint8Array(16)), MIN_PASSES);
        trial.fill(0);
        const trialMs = Math.max(1, performance.now() - start);
        const requested = Math.round(MIN_PASSES * seconds * 1000 / trialMs);
        const iterations = Math.max(MIN_PASSES, Math.min(MAX_PASSES, requested));
        const salt = crypto.getRandomValues(new Uint8Array(16));
        const nonce = crypto.getRandomValues(new Uint8Array(12));
        const header = makeHeader(iterations, base64url(salt), base64url(nonce));
        progress("deriving", { iterations, memoryKiB: MEMORY_KIB });
        const measuredStart = performance.now();
        keyBytes = await derive(passwordData, salt, iterations);
        const measuredMs = performance.now() - measuredStart;
        const aes = await crypto.subtle.importKey("raw", keyBytes, "AES-GCM", false, ["encrypt"]);
        progress("encrypting");
        const ciphertext = await crypto.subtle.encrypt({ name: "AES-GCM", iv: nonce, tagLength: 128,
          additionalData: authenticationData(header) }, aes, plaintext);
        return { text: JSON.stringify({ ...header, ciphertext: base64url(new Uint8Array(ciphertext)) }, null, 2) + "\n",
          parameters: parameters(header), measuredMs, targetSeconds: seconds,
          capped: requested > MAX_PASSES, minimumLimited: requested < MIN_PASSES };
      } finally { passwordData.fill(0); plaintext.fill(0); keyBytes?.fill(0); }
    }
    async function decrypt(text, password) {
      const parsed = parseFile(text);
      const passwordData = passwordBytes(password);
      let keyBytes, plaintext;
      try {
        progress("deriving", parameters(parsed.header));
        keyBytes = await derive(passwordData, parsed.salt, parsed.header.kdf.iterations);
        const aes = await crypto.subtle.importKey("raw", keyBytes, "AES-GCM", false, ["decrypt"]);
        progress("decrypting");
        try {
          plaintext = new Uint8Array(await crypto.subtle.decrypt({ name: "AES-GCM", iv: parsed.nonce, tagLength: 128,
            additionalData: parsed.aad }, aes, parsed.ciphertext));
        } catch { throw new Error("The password is incorrect or this key file has been changed."); }
        return { ...await importIdentity(plaintext), parameters: parameters(parsed.header) };
      } finally { passwordData.fill(0); keyBytes?.fill(0); plaintext?.fill(0); }
    }
    self.onmessage = async ({ data }) => {
      try {
        let result;
        if (data.operation === "encrypt") result = await encrypt(data.identity, data.password, data.seconds);
        else if (data.operation === "decrypt") result = await decrypt(data.text, data.password);
        else throw invalid();
        self.postMessage({ kind: "result", result });
      } catch (error) { self.postMessage({ kind: "error", message: error?.message || "Could not process the wallet key file." }); }
      finally { self.close(); }
    };
    return;
  }

  function run(request, options) {
    return new Promise((resolve, reject) => {
      if (options.signal?.aborted) { reject(new DOMException("Cancelled.", "AbortError")); return; }
      const worker = new Worker(scriptURL, { name: "DISSY wallet key file" });
      let finished = false;
      const finish = (callback, value) => {
        if (finished) return;
        finished = true;
        options.signal?.removeEventListener("abort", abort);
        worker.terminate();
        callback(value);
      };
      const abort = () => finish(reject, new DOMException("Cancelled.", "AbortError"));
      options.signal?.addEventListener("abort", abort, { once: true });
      worker.onmessage = ({ data }) => {
        if (finished) return;
        if (data.kind === "result") finish(resolve, data.result);
        else if (data.kind === "error") finish(reject, new Error(data.message));
        else if (data.kind === "progress") {
          try { options.onProgress?.(data); } catch (error) { finish(reject, error); }
        }
      };
      worker.onerror = event => { event.preventDefault(); finish(reject, new Error("The browser could not process this key file. Its WebAssembly or memory support may be unavailable.")); };
      try { worker.postMessage(request); } catch (error) { finish(reject, error); }
    });
  }
  globalThis.DissyKeyfile = Object.freeze({
    maxFileBytes: MAX_FILE_BYTES,
    async encrypt(identity, password, options = {}) {
      passwordBytes(password).fill(0);
      const seconds = options.seconds ?? 1;
      if (![1, 3, 5].includes(seconds)) throw new Error("Choose an approximate unlock time of 1, 3, or 5 seconds.");
      return run({ operation: "encrypt", identity, password, seconds }, options);
    },
    async decrypt(text, password, options = {}) {
      parseFile(text); // Reject hostile resource requests before any Worker/KDF.
      passwordBytes(password).fill(0);
      return run({ operation: "decrypt", text, password }, options);
    },
  });
})();
