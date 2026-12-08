import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { webcrypto } from "node:crypto";
import test from "node:test";
import vm from "node:vm";

const source = (await readFile(new URL("./static/app.js", import.meta.url), "utf8"))
  .replace(/^void start\(\);$/m, "");
const html = await readFile(new URL("./static/index.html", import.meta.url), "utf8");
const testKeys = await webcrypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-384" }, false, ["sign", "verify"]);
const testPublic = Buffer.from(await webcrypto.subtle.exportKey("raw", testKeys.publicKey)).toString("hex");
const A = "a".repeat(64), B = "b".repeat(64);
const TIME = "2026-10-07T10:11:12.123456789Z";
const DEADLINE = "2026-10-07T10:12:12.000Z";

class Element {
  constructor(tag = "div") { this.tag = tag; this.children = []; this.dataset = {}; this.attributes = {}; this.hidden = false; this.value = ""; this.content = ""; }
  set textContent(value) { this.content = String(value); this.children = []; }
  get textContent() { return this.content + this.children.map(child => child.textContent).join(""); }
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.content = ""; this.children = children; }
  setAttribute(name, value) { this.attributes[name] = value; }
  removeAttribute(name) { delete this.attributes[name]; }
  addEventListener() {}
  setCustomValidity(value) { this.validity = value; }
  querySelectorAll() { return []; }
  get firstElementChild() { return this.children[0] ??= new Element("span"); }
  reset() {}
}

// Transactions run in order, request callbacks may add further requests, and
// writes become visible only at commit. Exercise the app's real storage helpers
// rather than replacing their asynchronous compare-and-swap with Map writes.
function memoryDatabase(storage, { strict = true } = {}) {
  const waiting = [];
  const writes = [];
  const controls = { failNextWrite: null, holdNextWrite: null };
  let running = false;
  function advance() {
    if (running || !waiting.length) return;
    running = true;
    const tx = waiting.shift();
    tx.values = new Map(storage);
    queueMicrotask(() => drain(tx));
  }
  function finish(tx, error) {
    if (tx.finished) return;
    if (!error && tx.mode === "readwrite" && !tx.commitReleased && controls.holdNextWrite) {
      const gate = controls.holdNextWrite;
      controls.holdNextWrite = null;
      tx.commitReleased = true;
      gate.entered.resolve();
      gate.resume.promise.then(() => finish(tx));
      return;
    }
    if (!error && tx.mode === "readwrite" && controls.failNextWrite) {
      error = controls.failNextWrite;
      controls.failNextWrite = null;
    }
    tx.finished = true;
    if (error) tx.error = error;
    else if (tx.mode === "readwrite") {
      storage.clear();
      for (const [key, value] of tx.values) storage.set(key, value);
    }
    queueMicrotask(() => {
      if (error) tx.onabort?.({ target: tx });
      else tx.oncomplete?.({ target: tx });
      running = false;
      advance();
    });
  }
  function drain(tx) {
    if (tx.finished) return;
    const operation = tx.requests.shift();
    if (!operation) { finish(tx); return; }
    try {
      operation.request.result = operation.action();
      operation.request.onsuccess?.({ target: operation.request });
    } catch (error) {
      operation.request.error = error;
      operation.request.onerror?.({ target: operation.request });
      finish(tx, error);
      return;
    }
    queueMicrotask(() => drain(tx));
  }
  return {
    controls, writes,
    transaction(name, mode, options = {}) {
      assert.equal(name, "state");
      const tx = { mode, durability: strict ? options.durability ?? "default" : "default", requests: [], finished: false, error: null };
      if (mode === "readwrite") writes.push(tx);
      function request(action) {
        const result = {};
        tx.requests.push({ request: result, action });
        return result;
      }
      const store = {
        transaction: tx,
        get: key => request(() => structuredClone(tx.values.get(key))),
        add: (value, key) => request(() => {
          if (tx.values.has(key)) throw new DOMException("Duplicate record", "ConstraintError");
          tx.values.set(key, structuredClone(value));
          return key;
        }),
        put: (value, key) => request(() => { tx.values.set(key, structuredClone(value)); return key; }),
        delete: key => request(() => { tx.values.delete(key); }),
        clear: () => request(() => { tx.values.clear(); }),
      };
      tx.objectStore = () => store;
      tx.abort = () => finish(tx, new DOMException("Transaction aborted", "AbortError"));
      waiting.push(tx);
      queueMicrotask(advance);
      return tx;
    },
    close() {},
  };
}

function fixture({ storage = new Map(), db = memoryDatabase(storage), recoveryReady = true } = {}) {
  const elements = new Map(Array.from(html.matchAll(/\bid="([^"]+)"/g), match => [match[1], new Element()]));
  elements.get("valid-for").value = html.match(/id="valid-for"[^>]*value="([^"]+)"/)[1];
  let now = Date.parse("2026-10-07T10:11:12.000Z");
  class Clock extends Date {
    constructor(...args) { super(...(args.length ? args : [now])); }
    static now() { return now; }
  }
  const context = vm.createContext({
    location: { origin: "http://127.0.0.1:8085" }, navigator: {},
    document: {
      getElementById(id) { assert.ok(elements.has(id), `Missing wallet element #${id}`); return elements.get(id); },
      createElement: tag => new Element(tag),
      createTextNode(value) { const node = new Element("text"); node.textContent = value; return node; },
    },
    crypto: webcrypto, TextEncoder, TextDecoder, URL, URLSearchParams, Date: Clock, DOMException,
    btoa: value => Buffer.from(value, "binary").toString("base64"),
    atob: value => Buffer.from(value, "base64").toString("binary"),
    fetch: () => { throw new Error("Unexpected network request"); },
  });
  vm.runInContext(source, context);
  const state = vm.runInContext("state", context);
  context.testDatabase = db;
  vm.runInContext("database = Promise.resolve(testDatabase)", context);
  state.address = A; state.ready = true; state.recoveryReady = recoveryReady;
  state.snapshot = recoveryReady ? { edge: state.edgeURL, nid: state.nid, address: A, readerID: "dummy", height: 0, timeUTC: null } : null;
  state.identity = storage.get("identity") ?? {version: 1, privateKey: testKeys.privateKey, publicKey: testPublic};
  if (!storage.has("identity")) storage.set("identity", state.identity);
  return { context, state, storage, db, get: id => elements.get(id), setNow: value => { now = Date.parse(value); } };
}

async function identity(run) {
  const keys = await webcrypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-384" }, false, ["sign", "verify"]);
  run.state.identity = {
    version: 1, privateKey: keys.privateKey,
    publicKey: Buffer.from(await webcrypto.subtle.exportKey("raw", keys.publicKey)).toString("hex"),
  };
  run.storage.set("identity", run.state.identity);
  return keys;
}

async function candidateIdentity(extractable = true) {
  const keys = await webcrypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-384" }, extractable, ["sign", "verify"]);
  return {
    version: 1,
    privateKey: keys.privateKey,
    publicKey: Buffer.from(await webcrypto.subtle.exportKey("raw", keys.publicKey)).toString("hex"),
  };
}

function deferred() {
  let resolve;
  const promise = new Promise(done => { resolve = done; });
  return { promise, resolve };
}

function holdSigning(run) {
  const entered = deferred(), resume = deferred();
  run.context.crypto = {
    getRandomValues: webcrypto.getRandomValues.bind(webcrypto),
    subtle: new Proxy(webcrypto.subtle, {
      get(target, property) {
        if (property === "sign") return async (...args) => {
          entered.resolve();
          await resume.promise;
          return target.sign(...args);
        };
        const value = target[property];
        return typeof value === "function" ? value.bind(target) : value;
      },
    }),
  };
  return { entered: entered.promise, resume: resume.resolve };
}

function tx(comment = "") { return { nid: "CSAUDUMB", sender: A, receiver: B, amount: 10, nonce: "c".repeat(64), comment, validUntil: DEADLINE }; }
function record(overrides = {}) {
  return { transaction: tx(), timeUTC: TIME, orderedHeight: 1, executedHeight: 2, executionIndex: 1, ...overrides };
}
function response(value) { return { ok: true, json: async () => value }; }
function recoveryKey(nid = "CSAUDUMB", address = A) { return "recovery:" + JSON.stringify([nid, address]); }
function recovery(run, nid = "CSAUDUMB", address = A) { return run.storage.get(recoveryKey(nid, address)); }
function reopen(run) { return fixture({ storage: run.storage, db: run.db, recoveryReady: false }); }
function holdWrite(run) {
  const entered = deferred(), resume = deferred();
  run.db.controls.holdNextWrite = { entered, resume };
  return { entered: entered.promise, resume: resume.resolve };
}
async function upgrade(run, oldVersion) {
  const db = run.db;
  db.objectStoreNames = { contains: name => name === "state" };
  run.context.indexedDB = {
    open(name, version) {
      assert.equal(name, "dissy-course-wallet");
      assert.equal(version, 4);
      const request = { result: db };
      queueMicrotask(() => {
        request.transaction = db.transaction("state", "readwrite");
        request.onupgradeneeded({ oldVersion, newVersion: version });
        request.transaction.oncomplete = () => request.onsuccess();
      });
      return request;
    },
  };
  vm.runInContext("database = undefined", run.context);
  await run.context.openDatabase();
}

function connect(run, { executed = [], outstanding = [], timedOut = [], balance = "100", height = 3, timeUTC = TIME,
  headHeight = height, headTimeUTC = timeUTC, readerID = "dummy", address = A } = {}) {
  const requests = [];
  run.context.fetch = async (rawURL, options = {}) => {
    const url = new URL(rawURL); requests.push(url);
    if (options.body) {
      url.claim = JSON.parse(Buffer.from(JSON.parse(options.body).payload, "base64"));
      assert.equal(options.method, "POST");
      assert.equal(url.claim.readerID, readerID);
      assert.equal(url.claim.operation, url.pathname.slice(5));
      assert.equal(url.claim.height, height);
    }
    const snapshot = { nid: "CSAUDUMB", address, height, timeUTC };
    switch (url.pathname) {
      case "/api/network": return response({ nid: "CSAUDUMB", readerID });
      case "/api/head": return response({ nid: "CSAUDUMB", height: headHeight, timeUTC: headTimeUTC });
      case "/api/balance": return response({ ...snapshot, balance });
      case "/api/transactions": return response({ ...snapshot, executed, outstanding, timedOut });
      default: throw new Error(`Unexpected request ${url}`);
    }
  };
  return requests;
}

test("comments count Unicode code points and preserve all user text", () => {
  const run = fixture();
  for (const text of ["🙂".repeat(280), "ø & < > \"\n\u2028\u2029", " a "]) {
    assert.equal(run.context.validateComment(text), text);
  }
  assert.throws(() => run.context.validateComment("🙂".repeat(281)), /280/);
  for (const invalid of ["\ud800", "\udfff", "a\ud800z"]) {
    assert.throws(() => run.context.validateComment(invalid), /Unicode/);
  }
  run.get("comment").value = "🙂".repeat(280);
  run.context.renderCommentCount();
  assert.equal(run.get("comment-count").textContent, "280 / 280");
  assert.equal(run.get("comment").validity, "");
  run.get("comment").value += "a";
  run.context.renderCommentCount();
  assert.match(run.get("comment").validity, /280/);
});

test("wallet signs original UTF-8 payload and keeps decoded transaction off wire", async () => {
  const run = fixture(), keys = await identity(run);
  run.get("receiver").value = B;
  run.get("amount").value = "10";
  run.get("comment").value = " ø & <script> 🙂\n\u2028 ";
  await run.context.createPayment();
  const pending = run.storage.get("pending");
  const bundle = JSON.parse(pending.body);
  assert.deepEqual(Object.keys(bundle), ["payload", "publicKey", "signature"]);
  const bytes = Buffer.from(bundle.payload, "base64");
  assert.equal(JSON.parse(bytes).comment, run.get("comment").value);
  assert.equal(JSON.parse(bytes).validUntil, DEADLINE);
  assert.equal(pending.version, 3);
  assert.equal(await webcrypto.subtle.verify({ name: "ECDSA", hash: "SHA-384" }, keys.publicKey, Buffer.from(bundle.signature, "hex"), bytes), true);
  pending.transaction.comment = "Untrusted local display data";
  await run.context.validatePending(pending);
  assert.equal(pending.transaction.comment, run.get("comment").value);
});

test("retry sends exactly the saved bytes after uncertain delivery", async () => {
  const run = fixture(); await identity(run);
  run.get("receiver").value = B; run.get("amount").value = "2"; run.get("comment").value = "retry & keep";
  await run.context.createPayment();
  const originalBody = run.state.pending.body;
  const originalDeadline = run.state.pending.transaction.validUntil;
  const requests = [];
  run.context.fetch = async (url, options) => { requests.push(options.body); throw new Error("Network interrupted"); };
  await assert.rejects(run.context.transmitPending(), /Retry the same payment/);
  run.setNow("2026-10-07T12:00:00Z");
  run.get("valid-for").value = "15";
  await assert.rejects(run.context.transmitPending(), /Retry the same payment/);
  assert.deepEqual(requests, [originalBody, originalBody]);
  assert.equal(run.storage.get("pending").body, originalBody);
  assert.equal(run.storage.get("pending").transaction.validUntil, originalDeadline);
});

test("validity is chosen on the phone with no dependency on stale ledger time", async () => {
  const run = fixture(); await identity(run);
  run.get("receiver").value = B; run.get("amount").value = "1";
  run.state.snapshot = { ...run.state.snapshot, timeUTC: "2025-01-01T00:00:00Z" };
  run.get("valid-for").value = "2.5";
  await run.context.createPayment();
  assert.equal(run.state.pending.transaction.validUntil, "2026-10-07T10:13:42.000Z");
  for (const invalid of ["", "0", "-1", "Infinity", "no", "1e30"]) {
    run.get("valid-for").value = invalid;
    assert.throws(() => run.context.parsePaymentInput(), /validity period/);
  }
});

test("deadline comparison accepts Go formatting but keeps sub-millisecond changes distinct", () => {
  const run = fixture();
  const transaction = tx();
  assert.equal(JSON.stringify(run.context.canonicalTransaction(transaction)), JSON.stringify(run.context.canonicalTransaction({ ...transaction, validUntil: "2026-10-07T10:12:12Z" })));
  assert.notEqual(JSON.stringify(run.context.canonicalTransaction(transaction)), JSON.stringify(run.context.canonicalTransaction({ ...transaction, validUntil: "2026-10-07T10:12:12.000000001Z" })));
});

test("a queued acknowledgement resolves only after an authorized history observes timeout", async () => {
  const run = fixture(); await identity(run);
  run.get("receiver").value = B; run.get("amount").value = "10";
  await run.context.createPayment();
  const transaction = { ...run.state.pending.transaction, validUntil: "2026-10-07T10:12:12Z" };
  const originalBody = run.state.pending.body;
  const now = "2026-10-07T10:13:12Z";
  connect(run, { timeUTC: now, timedOut: [record({ transaction, executedHeight: 0, executionIndex: 0, timedOutHeight: 3, timedOutTimeUTC: now })] });
  const read = run.context.fetch;
  run.context.fetch = async (url, options) => {
    if (new URL(url).pathname !== "/api/payments") return read(url, options);
    assert.equal(options.body, originalBody);
    return response({ transaction, status: "queued" });
  };
  await run.context.transmitPending();
  assert.equal(run.state.pending, null);
  assert.equal(run.get("receipt-status").textContent, "Timed out");
  assert.equal(run.get("receipt-summary").textContent, "10 credits not sent");
  assert.match(run.get("receipt-status-note").textContent, /Ledger time passed/);
  assert.match(run.get("notice").textContent, /without executing/);
  assert.equal(recovery(run).receipt.payment.payload, JSON.parse(originalBody).payload);
});

test("balance and transaction lists use one head height, with separate ledger and refresh times", async () => {
  const run = fixture();
  const requests = connect(run, { balance: "900719925474099312345" });
  await run.context.refreshBalance();
  assert.equal(requests.some(url => url.pathname === "/api/transactions"), true);
  assert.equal(run.get("balance").textContent.replace(/[^0-9]/g, ""), "900719925474099312345");
  assert.equal(run.get("ledger-height").textContent, "3");
  assert.equal(run.get("ledger-time").textContent, "2026-10-07 10:11:12 UTC");
  assert.match(run.get("balance-updated").textContent, /^Refreshed /);
  run.state.view = "transactions";
  await run.context.refreshBalance();
  for (const url of requests.filter(url => ["/api/balance", "/api/transactions"].includes(url.pathname))) {
    assert.equal(url.claim.height, 3);
    assert.equal(url.search, "");
  }
  assert.equal(run.get("transactions-content").hidden, false);
  assert.equal(run.get("transactions-height").textContent, "Height 3");
});

test("waiting and failed refreshes retain the last complete balance snapshot until a new read succeeds", async () => {
  const run = fixture();
  connect(run, { balance: "91" });
  await run.context.refreshBalance();
  const snapshot = run.state.snapshot;
  const timestamp = run.get("balance-updated").title;
  const waiting = deferred();
  run.setNow("2026-10-07T10:15:00Z");
  run.context.fetch = () => waiting.promise;
  const refresh = run.context.refreshBalance();
  assert.equal(run.get("balance").textContent, "91");
  assert.equal(run.state.balanceRefresh, "pending");
  assert.match(run.get("balance-updated").textContent, /Updating/);
  assert.equal(run.get("balance-updated").title, timestamp);
  waiting.resolve({ ok: false, status: 504, json: async () => ({ error: "Read did not complete" }) });
  await refresh;
  assert.equal(run.state.snapshot, snapshot);
  assert.equal(run.get("balance").textContent, "91");
  assert.equal(run.get("ledger-height").textContent, "3");
  assert.equal(run.get("ledger-time").textContent, "2026-10-07 10:11:12 UTC");
  assert.equal(run.get("balance-updated").title, timestamp);
  assert.match(run.get("balance-updated").textContent, /Showing last known balance/);
  assert.equal(run.state.balanceRefresh, "failed");

  connect(run, { balance: "92", height: 4, timeUTC: "2026-10-07T10:14:00Z" });
  await run.context.refreshBalance();
  assert.equal(run.get("balance").textContent, "92");
  assert.equal(run.get("ledger-height").textContent, "4");
  assert.equal(run.get("ledger-time").textContent, "2026-10-07 10:14:00 UTC");
  assert.equal(run.state.balanceRefresh, "idle");
  assert.equal(run.state.snapshot.refreshedAt, "2026-10-07T10:15:00.000Z");
  assert.doesNotMatch(run.get("balance-updated").textContent, /Updating|last known/);
});

test("a failed balance read never publishes the newly selected head", async () => {
  const run = fixture();
  connect(run, { balance: "91" });
  await run.context.refreshBalance();
  const previous = run.state.snapshot;
  connect(run, { height: 8 });
  const fetch = run.context.fetch;
  run.context.fetch = (url, options) => new URL(url).pathname === "/api/balance"
    ? response({ nid: "CSAUDUMB", address: A, height: 9, timeUTC: TIME, balance: "1000" })
    : fetch(url, options);
  await run.context.refreshBalance();
  assert.equal(run.state.snapshot, previous);
  assert.equal(run.get("balance").textContent, "91");
  assert.equal(run.get("ledger-height").textContent, "3");
});

test("reader changes identify the retained source; account and network changes clear it", async () => {
  const run = fixture();
  connect(run);
  await run.context.refreshBalance();
  run.state.edgeURL = "https://second-reader.example";
  run.context.fetch = async () => { throw new Error("Unavailable"); };
  await run.context.refreshBalance();
  assert.equal(run.get("balance").textContent, "100");
  assert.match(run.get("balance-updated").textContent, /via dummy/);
  assert.match(run.get("balance-updated").title, /127\.0\.0\.1/);

  for (const field of ["nid", "address"]) {
    const other = fixture();
    connect(other);
    await other.context.refreshBalance();
    other.state[field] = field === "nid" ? "CSAUMAIN" : B;
    other.context.fetch = async () => { throw new Error("Unavailable"); };
    await other.context.refreshBalance();
    assert.equal(other.state.snapshot, null);
    for (const id of ["balance", "ledger-height", "ledger-time"]) assert.equal(other.get(id).textContent, "—");
    assert.equal(other.get("balance-updated").title, "");
    assert.equal(other.get("balance-updated").textContent, "Balance unavailable");
  }
  run.context.invalidateWallet("Key changed in another tab");
  assert.equal(run.state.snapshot, null);
  assert.equal(run.get("balance").textContent, "—");
});

test("failure before the first read has no cached balance and an obsolete failure cannot replace success", async () => {
  const run = fixture({ recoveryReady: false });
  await run.context.refreshBalance();
  assert.equal(run.state.snapshot, null);
  assert.equal(run.get("balance").textContent, "—");
  const waiting = deferred();
  run.context.fetch = () => waiting.promise;
  const obsolete = run.context.refreshBalance();
  connect(run, { balance: "92" });
  await run.context.refreshBalance();
  waiting.resolve({ ok: false, status: 504, json: async () => ({}) });
  await obsolete;
  assert.equal(run.get("balance").textContent, "92");
  assert.equal(run.state.balanceRefresh, "idle");
  assert.doesNotMatch(run.get("balance-updated").textContent, /last known/);
});

test("rendering follows execution order and treats comment markup as text", async () => {
  const run = fixture(); run.state.view = "transactions";
  const late = record({ transaction: tx('<img src=x onerror="alert(1)">'), orderedHeight: 2, executionIndex: 1 });
  const early = record({ transaction: { ...tx("older ordered, later executed"), nonce: "d".repeat(64) }, orderedHeight: 1, executionIndex: 2 });
  connect(run, { executed: [late, early] });
  await run.context.refreshBalance();
  const list = run.get("executed-transactions");
  assert.equal(list.children.length, 2);
  assert.match(list.children[0].textContent, /<img src=x onerror="alert\(1\)">/);
  assert.match(list.children[1].textContent, /older ordered, later executed/);
  const tags = node => [node.tag, ...node.children.flatMap(tags)];
  assert.equal(tags(list).includes("img"), false);
});

test("historical outstanding status changes only with the selected ledger height", async () => {
  const run = fixture(); run.state.view = "transactions";
  run.setNow("2026-10-09T12:00:00Z"); // Device time never decides ledger status.
  const pending = record({ executedHeight: 0, executionIndex: 0, timedOutHeight: 0 });
  connect(run, { outstanding: [pending], height: 2 });
  await run.context.refreshBalance();
  assert.equal(run.get("transactions-content").hidden, false);
  assert.match(run.get("outstanding-transactions").textContent, /Waiting for funds/);
  assert.match(run.get("outstanding-transactions").textContent, /Valid until/);
  assert.match(run.get("timed-out-transactions").textContent, /No timed-out/);

  const timeout = "2026-10-07T10:12:13Z";
  const timedOut = { ...pending, timedOutHeight: 3, timedOutTimeUTC: timeout };
  connect(run, { timedOut: [timedOut], timeUTC: timeout, height: 3 });
  await run.context.refreshBalance();
  assert.equal(run.get("transactions-content").hidden, false);
  assert.match(run.get("outstanding-transactions").textContent, /No outstanding/);
  const rendered = run.get("timed-out-transactions").textContent;
  assert.match(rendered, /Timed out/);
  assert.match(rendered, /2026-10-07 10:12:13 UTC · height 3/);

  const invalid = fixture({ recoveryReady: false }); invalid.state.view = "transactions";
  connect(invalid, { timedOut: [timedOut], timeUTC: TIME, height: 2 });
  await invalid.context.refreshBalance();
  assert.equal(invalid.get("transactions-content").hidden, true);
  assert.match(invalid.get("error").textContent, /invalid timed-out transaction/);
});

test("timeout list is ordered by timeout height then original ordering", async () => {
  const run = fixture(); run.state.view = "transactions";
  const timeout = "2026-10-07T10:12:13Z";
  const first = record({ executedHeight: 0, executionIndex: 0, timedOutHeight: 3, timedOutTimeUTC: timeout });
  const second = { ...first, orderedHeight: 2, transaction: { ...tx(), nonce: "d".repeat(64) } };
  connect(run, { timedOut: [first, second], timeUTC: timeout });
  await run.context.refreshBalance();
  assert.equal(run.get("transactions-content").hidden, false);
  connect(run, { timedOut: [second, first], timeUTC: timeout });
  await run.context.refreshBalance();
  assert.equal(run.get("transactions-content").hidden, true);
  assert.match(run.get("error").textContent, /outside timeout order/);
});

test("mismatched history snapshot is hidden rather than combined with current balance", async () => {
  const run = fixture({ recoveryReady: false }); run.state.view = "transactions";
  const requests = connect(run);
  const fetch = run.context.fetch;
  run.context.fetch = async (url, options) => {
    if (new URL(url).pathname === "/api/transactions") return response({ nid: "CSAUDUMB", address: A, height: 4, timeUTC: TIME, executed: [], outstanding: [] });
    return fetch(url, options);
  };
  await run.context.refreshBalance();
  assert.equal(run.get("balance").textContent, "—");
  assert.equal(run.get("transactions-content").hidden, true);
  assert.match(run.get("error").textContent, /does not match/);
  assert.ok(requests.length);
});

test("a stale head response cannot replace a later refresh", async () => {
  const run = fixture(); let firstHead;
  const oldHead = new Promise(resolve => { firstHead = resolve; });
  const entered = deferred();
  let headCalls = 0;
  run.context.fetch = async rawURL => {
    const url = new URL(rawURL);
    if (url.pathname === "/api/network") return response({ nid: "CSAUDUMB", readerID: "dummy" });
    if (url.pathname === "/api/head") {
      if (++headCalls === 1) { entered.resolve(); return oldHead; }
      return response({ nid: "CSAUDUMB", height: 2, timeUTC: TIME });
    }
    if (url.pathname === "/api/balance") return response({ nid: "CSAUDUMB", address: A, height: 2, timeUTC: TIME, balance: "102" });
    return response({ nid: "CSAUDUMB", address: A, height: 2, timeUTC: TIME, executed: [], outstanding: [], timedOut: [] });
  };
  const old = run.context.refreshBalance();
  await entered.promise;
  await run.context.refreshBalance();
  firstHead(response({ nid: "CSAUDUMB", height: 1, timeUTC: TIME }));
  await old;
  assert.equal(run.state.snapshot.height, 2);
  assert.equal(run.get("balance").textContent, "102");
});


test("owner signs operation, reader and exact height; account data stays out of URLs", async () => {
  const run = fixture();
  let request;
  run.context.fetch = async (url, options) => { request = { url, options }; return response({}); };
  await run.context.signedRead({ edge: "https://reader.example", nid: "CSAUMAIN", readerID: "Reader1", address: A, height: 17 }, "balance");
  assert.equal(request.url, "https://reader.example/api/balance");
  const envelope = JSON.parse(request.options.body), bytes = Buffer.from(envelope.payload, "base64");
  const claim = JSON.parse(bytes);
  assert.deepEqual(Object.keys(claim), ["nid", "account", "readerID", "requestID", "operation", "height"]);
  assert.equal(claim.readerID, "Reader1"); assert.equal(claim.height, 17); assert.equal(claim.operation, "balance");
  assert.equal(await webcrypto.subtle.verify({ name: "ECDSA", hash: "SHA-384" }, testKeys.publicKey, Buffer.from(envelope.signature, "hex"), bytes), true);
});

test("queued is not execution and retains the original payment until ledger inclusion", async () => {
  const run = fixture(); await identity(run);
  run.get("receiver").value = B; run.get("amount").value = "10";
  await run.context.createPayment();
  const original = run.state.pending.body;
  const transaction = run.state.pending.transaction;
  connect(run);
  const read = run.context.fetch;
  run.context.fetch = async (url, options) => new URL(url).pathname === "/api/payments"
    ? response({transaction, status:"queued"}) : read(url, options);
  await run.context.transmitPending();
  assert.equal(run.state.pending.body, original);
  assert.equal(run.storage.get("pending").body, original);
  assert.equal(run.storage.get("pending").queuedReceipt.status, "queued");
  assert.equal(recovery(run).receipt, null);
  assert.equal(run.get("receipt-status").textContent, "Queued for submission");
  assert.equal(run.get("receipt-summary").textContent, "10 credits queued");
  connect(run, {executed:[record({transaction})]});
  await run.context.refreshBalance();
  assert.equal(run.state.pending, null);
  assert.equal(run.get("receipt-status").textContent, "Executed");
  assert.equal(recovery(run).receipt.payment.payload, JSON.parse(original).payload);
});

test("first-use keys allow backups and reload as the same account", async () => {
  const fresh = fixture();
  fresh.storage.delete("identity");
  await fresh.context.loadOrCreateIdentity();
  assert.equal(fresh.state.identity.privateKey.extractable, true);
  assert.ok((await webcrypto.subtle.exportKey("pkcs8", fresh.state.identity.privateKey)).byteLength);
  assert.equal(fresh.storage.get("identity").publicKey, fresh.state.identity.publicKey);
  const publicKey = fresh.state.identity.publicKey, address = fresh.state.address;
  await fresh.context.loadOrCreateIdentity();
  assert.equal(fresh.state.identity.publicKey, publicKey);
  assert.equal(fresh.state.address, address);
});

test("the P-384 development upgrade starts a fresh wallet on each previous database version", async () => {
  for (const oldVersion of [1, 2, 3]) {
    const run = fixture(), original = run.state.identity.publicKey;
    run.storage.set("pending", { body: "old signed payment" });
    run.storage.set("receipt", { marker: "old account receipt" });
    run.storage.set(recoveryKey(), { height: 7 });
    await upgrade(run, oldVersion);
    assert.equal(run.storage.size, 0);
    await run.context.loadOrCreateIdentity();
    const replacement = run.state.identity;
    assert.notEqual(replacement.publicKey, original);
    assert.equal(replacement.privateKey.algorithm.namedCurve, "P-384");
    assert.equal(replacement.privateKey.extractable, true);
    await run.context.openDatabase();
    await run.context.loadOrCreateIdentity();
    assert.equal(run.state.identity.publicKey, replacement.publicKey);
  }
});

test("invalid imported identity leaves the existing key, receipt and pending payment untouched", async () => {
  const run = fixture(), candidate = await candidateIdentity();
  const original = run.storage.get("identity"), receipt = { marker: "existing receipt" }, pending = { body: "original signed bytes" };
  run.storage.set(recoveryKey(), receipt); run.storage.set("pending", pending);
  candidate.publicKey = original.publicKey;
  await assert.rejects(run.context.replaceIdentity(candidate, original.publicKey), /do not match/);
  assert.equal(run.storage.get("identity"), original);
  assert.equal(recovery(run), receipt);
  assert.equal(run.storage.get("pending"), pending);
});

test("a pending payment appearing during import validation prevents replacement", async () => {
  const run = fixture(), candidate = await candidateIdentity();
  const original = run.storage.get("identity"), receipt = { marker: "existing receipt" };
  run.storage.set(recoveryKey(), receipt);
  const signing = holdSigning(run);
  const importing = run.context.replaceIdentity(candidate, original.publicKey);
  await signing.entered;
  await run.context.writeRecords(store => store.add({ body: "another tab's signed payment" }, "pending"));
  signing.resume();
  await assert.rejects(importing, /pending payment/);
  assert.equal(run.storage.get("identity").publicKey, original.publicKey);
  assert.deepEqual(recovery(run), receipt);
  assert.equal(run.storage.get("pending").body, "another tab's signed payment");
});

test("competing imports replace one expected identity only once", async () => {
  const run = fixture(), expected = run.state.identity.publicKey;
  const candidates = await Promise.all([candidateIdentity(), candidateIdentity()]);
  const previous = { height: 8, timeUTC: TIME, receipt: { marker: "old account" } };
  run.storage.set(recoveryKey(), previous);
  const outcomes = await Promise.allSettled(candidates.map(candidate => run.context.replaceIdentity(candidate, expected)));
  const winner = outcomes.findIndex(outcome => outcome.status === "fulfilled");
  assert.notEqual(winner, -1);
  assert.equal(outcomes.filter(outcome => outcome.status === "fulfilled").length, 1);
  assert.match(outcomes[1 - winner].reason.message, /key changed/);
  assert.equal(run.storage.get("identity").publicKey, candidates[winner].publicKey);
  assert.deepEqual(recovery(run), previous);
  assert.equal(outcomes[winner].value, await run.context.validateIdentity(candidates[winner]));
});

test("a payment signed in a stale tab cannot claim the new account's pending slot", async () => {
  const run = fixture(), candidate = await candidateIdentity();
  run.get("receiver").value = B; run.get("amount").value = "2";
  const signing = holdSigning(run);
  const creating = run.context.createPayment();
  await signing.entered;
  await run.context.writeRecords(store => store.put(candidate, "identity"));
  signing.resume();
  await assert.rejects(creating, /key changed/);
  assert.equal(run.storage.get("identity").publicKey, candidate.publicKey);
  assert.equal(run.storage.has("pending"), false);
  assert.equal(run.state.pending, null);
});

test("a delayed submission acknowledgement cannot overwrite the replacement account's receipt", async () => {
  const run = fixture(), candidate = await candidateIdentity();
  run.get("receiver").value = B; run.get("amount").value = "2";
  await run.context.createPayment();
  const transaction = run.state.pending.transaction;
  const entered = deferred(), reply = deferred();
  run.context.fetch = async url => {
    assert.equal(new URL(url).pathname, "/api/payments");
    entered.resolve();
    return reply.promise;
  };
  const sending = run.context.transmitPending();
  await entered.promise;
  // Another tab confirms this payment and imports a key. The old request can
  // still complete, but its response belongs to the old account.
  await run.context.writeRecords(store => {
    store.delete("pending");
    store.put({ height: 3, timeUTC: TIME, receipt: { transaction, status: "executed" } }, recoveryKey());
  });
  const newAddress = await run.context.replaceIdentity(candidate, run.state.identity.publicKey);
  const newReceipt = { height: 4, timeUTC: TIME, receipt: { marker: "new account's receipt" } };
  await run.context.writeRecords(store => store.put(newReceipt, recoveryKey("CSAUDUMB", newAddress)));
  reply.resolve(response({ transaction, status: "queued" }));
  await assert.rejects(sending, /key changed/);
  assert.equal(run.storage.get("identity").publicKey, candidate.publicKey);
  assert.deepEqual(recovery(run, "CSAUDUMB", newAddress), newReceipt);
  assert.equal(run.storage.has("pending"), false);
});

test("a stale tab cannot sign an account read after another tab replaces its key", async () => {
  const run = fixture(), candidate = await candidateIdentity();
  await run.context.replaceIdentity(candidate, run.state.identity.publicKey);
  await assert.rejects(run.context.signedRead({ edge: "https://reader.example", nid: "CSAUMAIN", readerID: "Reader1", address: A, height: 17 }, "balance"), /key changed/);
});

test("aborting a guarded transaction rolls back writes made before rejection", async () => {
  const run = fixture(), before = { marker: "before" };
  run.storage.set(recoveryKey(), before);
  await assert.rejects(run.context.guardedRecords(run.state.identity.publicKey, (store, fail) => {
    const writing = store.put({ marker: "must not commit" }, recoveryKey());
    writing.onsuccess = () => fail(new Error("Rejected after a request completed"));
  }), /Rejected after a request completed/);
  assert.deepEqual(recovery(run), before);
});

test("no payment leaves the browser before its strict pending write commits", async () => {
  const run = fixture();
  run.get("receiver").value = B; run.get("amount").value = "2";
  const gate = holdWrite(run), sent = [];
  run.context.fetch = async (url, options) => {
    sent.push(options.body);
    assert.equal(run.storage.get("pending").body, options.body);
    throw new Error("Response lost");
  };
  const sending = run.context.sendPayment(false);
  await gate.entered;
  assert.equal(run.storage.has("pending"), false);
  assert.equal(sent.length, 0);
  gate.resume();
  await sending;
  assert.equal(sent.length, 1);
  assert.equal(run.storage.get("pending").body, sent[0]);
  assert.ok(run.db.writes.length > 0);
  assert.ok(run.db.writes.every(tx => tx.durability === "strict"));
});

test("a browser reopening after the pending write retries identical bytes through another reader", async () => {
  const first = fixture();
  first.get("receiver").value = B; first.get("amount").value = "2";
  await first.context.createPayment();
  const original = first.storage.get("pending").body;
  const resumed = reopen(first);
  resumed.state.edgeURL = "https://second-reader.example";
  resumed.state.pending = await resumed.context.validatePending(await resumed.context.readRecord("pending"));
  resumed.setNow("2026-10-09T12:00:00Z");
  const sent = [];
  resumed.context.fetch = async (url, options) => {
    assert.equal(new URL(url).origin, resumed.state.edgeURL);
    sent.push(options.body);
    throw new Error("Still unavailable");
  };
  await assert.rejects(resumed.context.transmitPending(), /Retry the same payment/);
  assert.deepEqual(sent, [original]);
  assert.equal(resumed.storage.get("pending").body, original);
  assert.equal(resumed.state.recoveryReady, false);
});

test("startup restores its saved height before enabling payments without needing a fresh head", async () => {
  const run = fixture({ recoveryReady: false });
  const address = await run.context.validateIdentity(run.state.identity);
  run.storage.set(recoveryKey("CSAUDUMB", address), { height: 4, timeUTC: TIME, receipt: null });
  run.context.isSecureContext = true;
  run.context.indexedDB = {};
  run.context.localStorage = { getItem: () => null };
  run.state.ready = false;
  const requests = connect(run, { address, height: 4, headHeight: 1, balance: "91" });
  const fetch = run.context.fetch, entered = deferred(), reply = deferred();
  run.context.fetch = async (url, options) => {
    if (url === "/config.json") return { ok: false };
    if (new URL(url).pathname === "/api/balance") { entered.resolve(); await reply.promise; }
    return fetch(url, options);
  };
  const starting = run.context.start();
  await entered.promise;
  assert.equal(run.state.recoveryReady, false);
  assert.equal(run.get("payment-fields").disabled, true);
  reply.resolve();
  await starting;
  assert.equal(run.state.recoveryReady, true);
  assert.equal(run.state.snapshot.height, 4);
  assert.equal(run.get("payment-fields").disabled, false);
  assert.equal(run.get("balance").textContent, "91");
  assert.equal(requests.some(url => url.pathname === "/api/head"), false);
});

test("confirmation, floor and pending removal commit together and survive reopening", async () => {
  const first = fixture();
  first.get("receiver").value = B; first.get("amount").value = "10";
  await first.context.createPayment();
  const pending = first.storage.get("pending");
  const run = reopen(first);
  run.state.pending = await run.context.validatePending(await run.context.readRecord("pending"));
  connect(run, { executed: [record({ transaction: pending.transaction })], balance: "90" });
  const gate = holdWrite(run), reading = run.context.refreshBalance();
  await gate.entered;
  assert.equal(run.storage.get("pending").body, pending.body);
  assert.equal(recovery(run), undefined);
  assert.equal(run.state.recoveryReady, false);
  assert.notEqual(run.get("balance").textContent, "90");
  assert.notEqual(run.get("receipt-status").textContent, "Executed");
  gate.resume();
  await reading;
  assert.equal(run.storage.has("pending"), false);
  assert.equal(recovery(run).height, 3);
  assert.equal(recovery(run).receipt.status, "executed");
  assert.equal(recovery(run).receipt.payment.payload, pending.payment.payload);
  assert.equal(run.state.recoveryReady, true);
  assert.equal(run.get("balance").textContent, "90");

  const resumed = reopen(run);
  resumed.state.edgeURL = "https://second-reader.example";
  const requests = connect(resumed, { headHeight: 1, headTimeUTC: "2026-10-07T10:00:00Z", height: 3,
    readerID: "Reader2", executed: [record({ transaction: pending.transaction })], balance: "90" });
  await resumed.context.refreshBalance();
  assert.equal(resumed.state.recoveryReady, true);
  assert.equal(resumed.state.snapshot.height, 3);
  assert.equal(resumed.state.snapshot.timeUTC, TIME);
  assert.equal(resumed.get("balance").textContent, "90");
  assert.equal(recovery(resumed).receipt.status, "executed");
  for (const request of requests.filter(url => url.claim)) {
    assert.equal(request.claim.height, 3);
    assert.equal(request.claim.readerID, "Reader2");
  }
});

test("failed confirmation commit keeps the old floor and original pending payment", async () => {
  const run = fixture();
  connect(run, { balance: "100" });
  await run.context.refreshBalance();
  const before = structuredClone(recovery(run));
  run.get("receiver").value = B; run.get("amount").value = "10";
  await run.context.createPayment();
  const pending = run.storage.get("pending");
  connect(run, { height: 4, balance: "90", executed: [record({ transaction: pending.transaction })] });
  run.db.controls.failNextWrite = new DOMException("Disk write failed", "UnknownError");
  await run.context.refreshBalance();
  assert.equal(run.storage.get("pending").body, pending.body);
  assert.deepEqual(recovery(run), before);
  assert.equal(run.get("balance").textContent, "100");
  assert.equal(run.get("ledger-height").textContent, "3");
  assert.notEqual(run.get("receipt-status").textContent, "Executed");
});

test("an HTTP rejection does not forget an uncertain signed payment", async () => {
  const run = fixture();
  run.get("receiver").value = B; run.get("amount").value = "2";
  await run.context.createPayment();
  const original = run.storage.get("pending").body;
  run.context.fetch = async () => ({ ok: false, status: 400, json: async () => ({ error: "Reader rejected this request" }) });
  await assert.rejects(run.context.transmitPending());
  assert.equal(run.storage.get("pending").body, original);
  assert.equal(run.state.pending.body, original);
  assert.equal(run.storage.has("receipt"), false);
});

test("a delayed queued acknowledgement cannot replace a confirmed receipt", async () => {
  const run = fixture();
  run.get("receiver").value = B; run.get("amount").value = "10";
  await run.context.createPayment();
  const transaction = run.state.pending.transaction;
  const entered = deferred(), reply = deferred();
  run.context.fetch = async () => { entered.resolve(); return reply.promise; };
  const sending = run.context.transmitPending();
  await entered.promise;
  connect(run, { executed: [record({ transaction })], balance: "90" });
  await run.context.refreshBalance();
  assert.equal(recovery(run).receipt.status, "executed");
  reply.resolve(response({ transaction, status: "queued" }));
  await sending;
  assert.equal(recovery(run).receipt.status, "executed");
  assert.equal(recovery(run).height, 3);
  assert.equal(run.get("receipt-status").textContent, "Executed");
  assert.equal(run.storage.has("pending"), false);
});

test("queuing another payment retains the prior confirmation and floor until the new payment is included", async () => {
  const run = fixture();
  run.get("receiver").value = B; run.get("amount").value = "10";
  await run.context.createPayment();
  const first = run.state.pending.transaction;
  const firstRecord = record({ transaction: first });
  connect(run, { executed: [firstRecord], balance: "90" });
  await run.context.refreshBalance();
  const confirmed = structuredClone(recovery(run));

  run.get("receiver").value = B; run.get("amount").value = "5";
  await run.context.createPayment();
  const second = run.state.pending.transaction, body = run.state.pending.body;
  const read = run.context.fetch;
  run.context.fetch = async (url, options) => new URL(url).pathname === "/api/payments"
    ? response({ transaction: second, status: "queued" }) : read(url, options);
  await run.context.transmitPending();
  assert.deepEqual(recovery(run), confirmed);
  assert.equal(run.storage.get("pending").body, body);
  assert.equal(run.storage.get("pending").queuedReceipt.transaction.nonce, second.nonce);
  assert.equal(run.get("receipt-status").textContent, "Queued for submission");
  assert.equal(run.get("receipt-summary").textContent, "5 credits queued");

  // The earlier confirmed payment still anchors recovery while the second one
  // is merely queued. A reader cannot make that earlier payment disappear.
  connect(run, { height: 4, balance: "100" });
  await run.context.refreshBalance();
  assert.deepEqual(recovery(run), confirmed);
  assert.equal(run.storage.get("pending").body, body);
  assert.equal(run.state.recoveryReady, false);

  connect(run, { height: 4, balance: "85", executed: [firstRecord,
    record({ transaction: second, orderedHeight: 4, executedHeight: 4, executionIndex: 2 })] });
  await run.context.refreshBalance();
  assert.equal(run.storage.has("pending"), false);
  assert.equal(recovery(run).height, 4);
  assert.equal(recovery(run).receipt.transaction.nonce, second.nonce);
  assert.equal(recovery(run).receipt.status, "executed");
  assert.equal(run.get("receipt-summary").textContent, "5 credits sent");
});

test("a floor advanced by another tab while signing prevents admission of a stale new payment", async () => {
  const run = fixture();
  run.get("receiver").value = B; run.get("amount").value = "2";
  const signing = holdSigning(run), creating = run.context.createPayment();
  await signing.entered;
  await run.context.writeRecords(store => store.put({ height: 5, timeUTC: TIME, receipt: null }, recoveryKey()));
  signing.resume();
  await assert.rejects(creating);
  assert.equal(run.storage.has("pending"), false);
  assert.equal(recovery(run).height, 5);
});

test("a browser without strict write durability fails before storing or sending a payment", async () => {
  const storage = new Map(), run = fixture({ storage, db: memoryDatabase(storage, { strict: false }) });
  run.get("receiver").value = B; run.get("amount").value = "2";
  let sent = 0;
  run.context.fetch = async () => { sent++; throw new Error("Should not send"); };
  await assert.rejects(run.context.createPayment(), /durab/i);
  assert.equal(run.storage.has("pending"), false);
  assert.equal(sent, 0);
});

test("a failed first observation commit cannot publish a balance or enable new payments", async () => {
  const run = fixture({ recoveryReady: false });
  connect(run, { balance: "91" });
  run.db.controls.failNextWrite = new DOMException("Disk write failed", "UnknownError");
  await run.context.refreshBalance();
  assert.equal(run.state.recoveryReady, false);
  assert.equal(run.state.snapshot, null);
  assert.notEqual(run.get("balance").textContent, "91");
  assert.equal(recovery(run), undefined);
  run.get("receiver").value = B; run.get("amount").value = "2";
  await assert.rejects(run.context.createPayment());
  assert.equal(run.storage.has("pending"), false);
});

test("recovery needs full history even when the wallet is showing only its balance", async () => {
  const run = fixture({ recoveryReady: false });
  const requests = connect(run, { balance: "91" }), fetch = run.context.fetch;
  run.context.fetch = async (url, options) => {
    if (new URL(url).pathname === "/api/transactions") throw new Error("History unavailable");
    return fetch(url, options);
  };
  await run.context.refreshBalance();
  assert.ok(requests.some(url => url.pathname === "/api/balance"));
  assert.equal(run.state.recoveryReady, false);
  assert.equal(run.state.snapshot, null);
  assert.equal(recovery(run), undefined);
  run.get("receiver").value = B; run.get("amount").value = "2";
  await assert.rejects(run.context.createPayment());
  assert.equal(run.storage.has("pending"), false);
});

test("a slower observation cannot overwrite a higher floor committed in another tab", async () => {
  const run = fixture({ recoveryReady: false });
  connect(run, { height: 3, balance: "91" });
  const fetch = run.context.fetch, entered = deferred(), reply = deferred();
  run.context.fetch = async (url, options) => {
    if (new URL(url).pathname !== "/api/transactions") return fetch(url, options);
    entered.resolve();
    await reply.promise;
    return fetch(url, options);
  };
  const reading = run.context.refreshBalance();
  await entered.promise;
  await run.context.writeRecords(store => store.put({ height: 5, timeUTC: TIME, receipt: null }, recoveryKey()));
  reply.resolve();
  await reading;
  assert.equal(recovery(run).height, 5);
  assert.equal(run.state.recoveryReady, false);
  assert.notEqual(run.state.snapshot?.height, 3);
  assert.notEqual(run.get("balance").textContent, "91");
});

test("the same saved height cannot acquire a different ledger timestamp", async () => {
  const run = fixture();
  connect(run, { height: 3, balance: "91" });
  await run.context.refreshBalance();
  const snapshot = run.state.snapshot, saved = structuredClone(recovery(run));
  connect(run, { height: 3, balance: "92", timeUTC: "2026-10-07T10:11:13Z" });
  await run.context.refreshBalance();
  assert.deepEqual(recovery(run), saved);
  assert.equal(run.state.snapshot, snapshot);
  assert.equal(run.get("balance").textContent, "91");
});

test("a later history cannot silently forget a previously confirmed payment", async () => {
  const run = fixture();
  run.get("receiver").value = B; run.get("amount").value = "10";
  await run.context.createPayment();
  connect(run, { executed: [record({ transaction: run.state.pending.transaction })], balance: "90" });
  await run.context.refreshBalance();
  const snapshot = run.state.snapshot, saved = structuredClone(recovery(run));
  assert.equal(saved.receipt.status, "executed");
  connect(run, { height: 4, balance: "100" });
  await run.context.refreshBalance();
  assert.deepEqual(recovery(run), saved);
  assert.equal(run.state.snapshot, snapshot);
  assert.equal(run.get("balance").textContent, "90");
  assert.equal(run.get("receipt-status").textContent, "Executed");
});
