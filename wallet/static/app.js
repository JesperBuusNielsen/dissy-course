const DB_NAME = "dissy-course-wallet";
const STORE = "state";
const SETTINGS_KEY = "dissy-course-wallet-settings";
const DEFAULT_NID = "CSAUDUMB";
const PENDING_VERSION = 3;
const encoder = new TextEncoder();
const $ = (id) => document.getElementById(id);

const state = {
  identity: null,
  address: "",
  edgeURL: location.origin,
  nid: DEFAULT_NID,
  pending: null,
  receipt: null,
  ready: false,
  recoveryReady: false,
  busy: false,
  keyBusy: false,
  refreshing: false,
  refreshVersion: 0,
  snapshot: null,
  balanceRefresh: "idle",
  view: "wallet",
};

let database;
let identityChannel;
function openDatabase() {
  if (database) return database;
  database = new Promise((resolve, reject) => {
    const request = indexedDB.open(DB_NAME, 4);
    request.onupgradeneeded = () => {
      if (request.result.objectStoreNames.contains(STORE)) {
        // The development switch to P-384 starts fresh accounts and histories.
        request.transaction.objectStore(STORE).clear();
      } else {
        request.result.createObjectStore(STORE);
      }
    };
    request.onsuccess = () => {
      request.result.onversionchange = () => {
        request.result.close();
        invalidateWallet("The wallet was updated in another tab. Reload this page before continuing.");
      };
      resolve(request.result);
    };
    request.onerror = () => reject(new Error("This browser could not open the wallet's local storage."));
    request.onblocked = () => reject(new Error("Close other wallet tabs, then reload to open local storage."));
  });
  return database;
}

async function readRecord(key) {
  const db = await openDatabase();
  return new Promise((resolve, reject) => {
    const tx = db.transaction(STORE, "readonly");
    const request = tx.objectStore(STORE).get(key);
    tx.oncomplete = () => resolve(request.result);
    tx.onabort = () => reject(tx.error || new Error("Could not read the saved wallet."));
  });
}

async function writeRecords(change) {
  const db = await openDatabase();
  return new Promise((resolve, reject) => {
    const tx = strictTransaction(db);
    try { change(tx.objectStore(STORE)); } catch (error) { tx.abort(); reject(error); return; }
    tx.oncomplete = () => resolve();
    tx.onabort = () => reject(tx.error || new Error("Could not save the wallet in this browser."));
  });
}

function strictTransaction(db) {
  const tx = db.transaction(STORE, "readwrite", { durability: "strict" });
  if (tx.durability !== "strict") {
    tx.abort();
    throw new Error("This browser does not support durable wallet writes. Use a current browser; no payment was sent.");
  }
  return tx;
}

// Identity replacement and payment writes share the same transaction boundary.
// Notifications improve the UI; this check is what protects against stale tabs.
async function guardedRecords(expectedPublicKey, change) {
  const db = await openDatabase();
  return new Promise((resolve, reject) => {
    const tx = strictTransaction(db), store = tx.objectStore(STORE);
    let problem;
    const fail = error => { problem = error; tx.abort(); };
    const request = store.get("identity");
    request.onsuccess = () => {
      try {
        if (request.result?.publicKey !== expectedPublicKey) {
          throw new Error("The wallet key changed in another tab. Reload before continuing.");
        }
        change(store, fail);
      } catch (error) { fail(error); }
    };
    tx.oncomplete = () => resolve();
    tx.onabort = () => reject(problem || tx.error || new Error("Could not save the wallet."));
  });
}

async function assertCurrentIdentity(identity) {
  if ((await readRecord("identity"))?.publicKey !== identity.publicKey) {
    throw new Error("The wallet key changed in another tab. Reload before continuing.");
  }
}

function recoveryKey({ nid, address }) {
  return "recovery:" + JSON.stringify([nid, address]);
}

function checkedRecovery(saved) {
  if (saved === undefined) return { height: 0, timeUTC: null, receipt: null };
  if (!Number.isSafeInteger(saved.height) || saved.height < 0) {
    throw new Error("The saved read height is invalid. It has not been reset.");
  }
  if (saved.height > 0) canonicalUTC(saved.timeUTC);
  return saved;
}

async function readRecovery(snapshot) {
  return checkedRecovery(await readRecord(recoveryKey(snapshot)));
}

function receiptForDisplay(saved, pending, snapshot) {
  return pending?.transaction?.nid === snapshot.nid && pending.transaction.sender === snapshot.address && pending.queuedReceipt
    ? pending.queuedReceipt : saved.receipt || null;
}

function receiptInHistory(source, activity, snapshot) {
  const transaction = source.transaction;
  if (!transaction || transaction.nid !== snapshot.nid || transaction.sender !== snapshot.address) return null;
  const identity = JSON.stringify(canonicalTransaction(transaction));
  for (const status of ["executed", "outstanding", "timedOut"]) {
    if (activity[status].some(record => JSON.stringify(canonicalTransaction(record.transaction)) === identity)) {
      return { payment: source.payment, transaction, status, height: snapshot.height,
        timeUTC: snapshot.timeUTC, edgeURL: snapshot.edge };
    }
  }
  return null;
}

// Every displayed read first advances this durable, account/network-specific
// floor. Confirmation and removal of the retry are part of the SAME commit.
async function commitObservation(snapshot, activity, stillCurrent = () => true) {
  let committed;
  const identity = state.identity;
  await guardedRecords(identity.publicKey, (store, fail) => {
    const request = store.get(recoveryKey(snapshot));
    request.onsuccess = () => {
      try {
        if (!stillCurrent()) throw new Error("A newer wallet read replaced this one.");
        const saved = checkedRecovery(request.result);
        if (snapshot.height < saved.height) throw new Error("Another wallet tab has read a later height. Refresh before continuing.");
        if (saved.timeUTC !== null && snapshot.height === saved.height &&
            canonicalUTC(snapshot.timeUTC) !== canonicalUTC(saved.timeUTC)) {
          throw new Error("This reader returned a different ledger at a saved height. The saved history has been kept.");
        }
        const pendingRequest = store.get("pending");
        pendingRequest.onsuccess = () => {
          try {
            if (!stillCurrent()) throw new Error("A newer wallet read replaced this one.");
            let pending = pendingRequest.result || null;
            let receipt = saved.receipt || null;
            const observedReceipt = receipt && receiptInHistory(receipt, activity, snapshot);
            if (receipt && receipt.status !== "queued" && !observedReceipt) {
              throw new Error("The reader's history is missing a previously confirmed payment. Recovery is incomplete; do not send it again as a new payment.");
            }
            if (observedReceipt) receipt = observedReceipt;
            const confirmation = pending?.version === PENDING_VERSION && receiptInHistory(pending, activity, snapshot);
            if (confirmation) {
              receipt = confirmation;
              store.delete("pending");
              pending = null;
            }
            store.put({ height: snapshot.height, timeUTC: snapshot.timeUTC, receipt }, recoveryKey(snapshot));
            committed = { pending, receipt, confirmed: Boolean(confirmation) };
          } catch (error) { fail(error); }
        };
      } catch (error) { fail(error); }
    };
  });
  return committed;
}

async function saveQueued(pending, receipt) {
  let saved = false;
  await guardedRecords(pending.payment.publicKey, (store) => {
    const request = store.get("pending");
    request.onsuccess = () => {
      if (request.result?.body !== pending.body) return;
      // Forwarding acknowledgement belongs to the uncertain attempt. It must
      // never replace the account's last durable ledger confirmation.
      store.put({ ...request.result, queuedReceipt: receipt }, "pending");
      saved = true;
    };
  });
  return saved;
}

async function replaceIdentity(candidate, expectedPublicKey) {
  const address = await validateIdentity(candidate);
  await guardedRecords(expectedPublicKey, (store, fail) => {
    const request = store.get("pending");
    request.onsuccess = () => {
      if (request.result !== undefined) {
        fail(new Error("Resolve the pending payment before importing a key. It has been kept unchanged."));
        return;
      }
      store.put(candidate, "identity");
      // Retain this account's read floor and confirmation if it is imported again.
    };
  });
  return address;
}

function invalidateWallet(message) {
  state.ready = false;
  state.recoveryReady = false;
  state.refreshVersion++;
  state.refreshing = false;
  clearBalanceSnapshot();
  renderControls();
  showError(new Error(message));
}

function hex(bytes) {
  return Array.from(new Uint8Array(bytes), (byte) => byte.toString(16).padStart(2, "0")).join("");
}

function base64(bytes) {
  return btoa(Array.from(bytes, (byte) => String.fromCharCode(byte)).join(""));
}

function fromBase64(value) {
  if (typeof value !== "string" || !/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(value)) {
    throw new Error("The signed payload is not valid base64.");
  }
  return Uint8Array.from(atob(value), (character) => character.charCodeAt(0));
}

function validUnicode(value) {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code >= 0xd800 && code <= 0xdbff) {
      const next = value.charCodeAt(++i);
      if (!(next >= 0xdc00 && next <= 0xdfff)) return false;
    } else if (code >= 0xdc00 && code <= 0xdfff) return false;
  }
  return true;
}

function validateComment(value) {
  if (typeof value !== "string" || !validUnicode(value)) throw new Error("The comment contains invalid Unicode.");
  if (Array.from(value).length > 280) throw new Error("Keep your comment within 280 Unicode characters.");
  return value;
}

function renderCommentCount() {
  const comment = $("comment").value;
  $("comment-count").textContent = `${Array.from(comment).length} / 280`;
  let error = "";
  try { validateComment(comment); } catch (problem) { error = problem.message; }
  $("comment").setCustomValidity(error);
  $("comment-count").dataset.invalid = String(Boolean(error));
}

function formatCredits(value) {
  if (typeof value !== "string" || !/^(0|[1-9][0-9]*)$/.test(value)) {
    throw new Error("The edge returned an invalid balance.");
  }
  return BigInt(value).toLocaleString();
}

function formatUTC(value) {
  if (typeof value !== "string" || !value.endsWith("Z") || !Number.isFinite(Date.parse(value))) {
    throw new Error("The edge returned an invalid ledger time.");
  }
  return new Date(value).toISOString().replace("T", " ").replace(/\.\d{3}Z$/, " UTC");
}

function canonicalUTC(value) {
  const parts = typeof value === "string" && value.match(/^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?Z$/);
  const time = Date.parse(value);
  if (!parts || !Number.isFinite(time) || new Date(time).toISOString().slice(0, 19) !== parts[1]) {
    throw new Error("The payment contains an invalid UTC time.");
  }
  // Go can omit zero fractional digits. Compare instants without dropping any
  // sub-millisecond precision, while retaining the original signed payload.
  return `${parts[1]}.${(parts[2] ?? "").padEnd(9, "0")}Z`;
}

function fromHex(value, bytes) {
  if (typeof value !== "string" || value.length !== bytes * 2 || !/^[0-9a-f]+$/.test(value)) {
    throw new Error("The saved wallet contains invalid hexadecimal data.");
  }
  return Uint8Array.from(value.match(/../g), (pair) => parseInt(pair, 16));
}

async function validateIdentity(identity) {
  if (!identity || identity.version !== 1 || !identity.privateKey ||
      identity.privateKey.type !== "private" ||
      identity.privateKey.algorithm?.name !== "ECDSA" ||
      identity.privateKey.algorithm?.namedCurve !== "P-384" ||
      !identity.privateKey.usages.includes("sign")) {
    throw new Error("The saved signing key could not be read. It has not been replaced.");
  }
  const raw = fromHex(identity.publicKey, 97);
  if (raw[0] !== 4) throw new Error("The saved public key has an invalid format. It has not been replaced.");
  const publicKey = await crypto.subtle.importKey("raw", raw, { name: "ECDSA", namedCurve: "P-384" }, false, ["verify"]);
  const probe = crypto.getRandomValues(new Uint8Array(32));
  const signature = await crypto.subtle.sign({ name: "ECDSA", hash: "SHA-384" }, identity.privateKey, probe);
  if (!await crypto.subtle.verify({ name: "ECDSA", hash: "SHA-384" }, publicKey, signature, probe)) {
    throw new Error("The saved private and public keys do not match. They have not been replaced.");
  }
  return hex(await crypto.subtle.digest("SHA-256", raw));
}

async function loadOrCreateIdentity() {
  let identity = await readRecord("identity");
  if (identity === undefined) {
    const pair = await crypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-384" }, true, ["sign", "verify"]);
    const candidate = { version: 1, privateKey: pair.privateKey, publicKey: hex(await crypto.subtle.exportKey("raw", pair.publicKey)) };
    try {
      // add, rather than put: if two tabs arrive together, keep the winner's key.
      await writeRecords((store) => store.add(candidate, "identity"));
    } catch (error) {
      if (error.name !== "ConstraintError") throw error;
    }
    // Sign with the stored CryptoKey before presenting the account as ready.
    identity = await readRecord("identity");
  }
  state.address = await validateIdentity(identity);
  state.identity = identity;
}

function normalizeEdgeURL(value) {
  let url;
  try { url = new URL(value); } catch { throw new Error("Enter a complete edge URL, starting with https://."); }
  const local = ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname);
  if (url.protocol !== "https:" && !(url.protocol === "http:" && local)) {
    throw new Error("The edge URL must use HTTPS. HTTP is allowed only for local development.");
  }
  if (url.username || url.password || url.search || url.hash) {
    throw new Error("Use an edge URL without a password, query string, or fragment.");
  }
  return url.href.replace(/\/+$/, "");
}

function validateNID(value) {
  if (typeof value !== "string") throw new Error("Enter a network ID.");
  const nid = value.trim();
  if (!nid || nid.length > 128 || /[\u0000-\u001f\u007f]/.test(nid)) {
    throw new Error("Enter a network ID between 1 and 128 characters, without control characters.");
  }
  // Never silently replace malformed UTF-16 when encoding signed text.
  if (!validUnicode(nid)) throw new Error("The network ID contains invalid Unicode.");
  return nid;
}

async function loadSettings() {
  let configured = location.origin;
  try {
    const response = await fetch("/config.json", { cache: "no-store", credentials: "omit" });
    if (response.ok) {
      const config = await response.json();
      if (typeof config.edgeURL === "string" && config.edgeURL) configured = config.edgeURL;
      if (typeof config.nid === "string") state.nid = validateNID(config.nid);
      // Deployment-provided shortcuts change the existing edge setting, never
      // the browser origin, stored identity, or original pending payment.
      if (Array.isArray(config.readers)) {
        const presets = $("reader-presets");
        for (const reader of config.readers) {
          if (typeof reader.name !== "string" || typeof reader.url !== "string") continue;
          const url = normalizeEdgeURL(reader.url);
          const button = document.createElement("button");
          button.type = "button";
          button.className = "text-button";
          button.textContent = `Use ${reader.name}`;
          button.addEventListener("click", () => {
            $("edge-url").value = url;
            $("settings-form").requestSubmit();
          });
          presets.append(button);
        }
        presets.hidden = presets.children.length === 0;
      }
    }
  } catch { /* A local installation may use the same origin without a config file. */ }
  state.edgeURL = normalizeEdgeURL(configured);
  const saved = localStorage.getItem(SETTINGS_KEY);
  if (saved) {
    const settings = JSON.parse(saved);
    state.edgeURL = normalizeEdgeURL(settings.edgeURL);
    state.nid = validateNID(settings.nid);
  }
  renderSettings();
}

function apiURL(edge, path) { return `${edge}${path}`; }

async function readJSON(response) {
  let body;
  try { body = await response.json(); } catch { throw new Error("The edge returned an unreadable response."); }
  if (!response.ok) {
    const error = new Error(typeof body.error === "string" ? body.error : `The edge returned HTTP ${response.status}.`);
    error.status = response.status;
    throw error;
  }
  return body;
}

function clearMessages() { $("notice").hidden = true; $("error").hidden = true; }
function showError(error) { $("error").textContent = error instanceof Error ? error.message : String(error); $("error").hidden = false; }
function showNotice(message) { $("notice").textContent = message; $("notice").hidden = false; }
function connection(label, kind = "") {
  $("connection-state").replaceChildren();
  const dot = document.createElement("span");
  dot.className = "status-dot";
  $("connection-state").append(dot, document.createTextNode(label));
  $("connection-state").dataset.state = kind;
}

function renderSettings() {
  $("edge-url").value = state.edgeURL;
  $("network-id").value = state.nid;
  $("network-label").textContent = state.nid;
}

function renderControls() {
  const working = state.busy || state.keyBusy;
  $("payment-fields").disabled = !state.ready || !state.recoveryReady || working || Boolean(state.pending);
  $("recovery-note").hidden = state.recoveryReady;
  $("recovery-note").textContent = state.balanceRefresh === "failed"
    ? "Recovery is incomplete. Your saved payment information is retained. Refresh or choose another reader before starting a new payment."
    : "Restoring your account history before starting a new payment…";
  $("copy-address").disabled = !state.ready;
  $("refresh-balance").disabled = !state.ready || state.refreshing;
  $("retry-payment").disabled = !state.ready || working;
  $("settings-form").querySelectorAll("input,button").forEach((element) => { element.disabled = working; });
  $("export-fields").disabled = !state.ready || working || !state.identity?.privateKey.extractable;
  $("import-fields").disabled = !state.ready || working || Boolean(state.pending);
  $("import-pending-note").hidden = !state.pending;
  $("cancel-key-operation").hidden = !state.keyBusy;
  $("pay-button").firstElementChild.textContent = state.busy ? "Sending…" : "Sign & send";
  $("retry-payment").textContent = state.busy ? "Sending same payment…" : "Retry same payment";
  $("pending-panel").hidden = !state.pending;
  if (state.pending) {
    const tx = state.pending.transaction;
    $("pending-description").textContent = `${tx.amount.toLocaleString()} credits on ${tx.nid}, to ${tx.receiver.slice(0, 10)}…${tx.receiver.slice(-6)}. Valid until ${formatUTC(tx.validUntil)}. Retrying sends the same signed payment through the edge selected in Settings.`;
    $("pending-json").value = state.pending.body;
  }
}

function validateHead(head, nid) {
  if (!head || head.nid !== nid || !Number.isSafeInteger(head.height) || head.height < 0 ||
      typeof head.timeUTC !== "string") throw new Error("The edge returned an invalid ledger head.");
  if (head.height > 0) formatUTC(head.timeUTC);
}

function validateSnapshot(body, snapshot) {
  if (!body || body.nid !== snapshot.nid || body.address !== snapshot.address ||
      body.height !== snapshot.height || body.timeUTC !== snapshot.timeUTC) {
    throw new Error("The edge response does not match the selected account and ledger height.");
  }
}

// The owner authorizes one operation at one height through the selected reader.
// Sign the original bytes, exactly as with payments; the edge cannot change h.
async function signedRead(snapshot, operation) {
  const identity = state.identity;
  if (snapshot.address !== state.address) throw new Error("The wallet account changed. Refresh before reading it.");
  await assertCurrentIdentity(identity);
  const claim = { nid: snapshot.nid, account: snapshot.address, readerID: snapshot.readerID,
    requestID: hex(crypto.getRandomValues(new Uint8Array(16))), operation, height: snapshot.height };
  const payload = encoder.encode(JSON.stringify(claim));
  const signature = await crypto.subtle.sign({ name: "ECDSA", hash: "SHA-384" }, identity.privateKey, payload);
  const bundle = { payload: base64(payload), publicKey: identity.publicKey, signature: hex(signature) };
  return fetch(apiURL(snapshot.edge, `/api/${operation}`), {
    method: "POST", headers: { "Content-Type": "application/json" }, credentials: "omit", cache: "no-store", body: JSON.stringify(bundle),
  }).then(readJSON);
}

function clearBalanceSnapshot() {
  state.snapshot = null;
  state.recoveryReady = false;
  state.balanceRefresh = "idle";
  $("balance").textContent = "—";
  $("ledger-height").textContent = "—";
  $("ledger-time").textContent = "—";
  $("balance-updated").textContent = "Not refreshed yet";
  $("balance-updated").title = "";
}

function renderBalanceReadStatus() {
  const snapshot = state.snapshot;
  const pending = state.balanceRefresh === "pending";
  const failed = state.balanceRefresh === "failed";
  if (!snapshot) {
    $("balance-updated").textContent = pending ? "Reading balance…" : failed ? "Balance unavailable" : "Not refreshed yet";
    return;
  }
  const time = new Date(snapshot.refreshedAt).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
  const source = snapshot.edge !== state.edgeURL ? ` via ${snapshot.readerID}` : "";
  const progress = pending ? " · Updating…" : failed ? " · Showing last known balance" : "";
  $("balance-updated").textContent = `Refreshed ${time}${source}${progress}`;
  $("balance-updated").title = `Last successful read: ${snapshot.refreshedAt}\nReader: ${snapshot.readerID} (${snapshot.edge})`;
}

async function refreshBalance({ reportError = true, recover = false } = {}) {
  const version = ++state.refreshVersion;
  const edge = state.edgeURL, nid = state.nid, address = state.address, identity = state.identity;
  const current = () => version === state.refreshVersion && state.identity === identity &&
    state.nid === nid && state.address === address && state.edgeURL === edge;
  // An old observation can remain visible, labelled as old. It does not unlock
  // a new payment until this recovery read has completed and been saved.
  if (!state.snapshot || state.snapshot.nid !== nid || state.snapshot.address !== address) clearBalanceSnapshot();
  state.recoveryReady = false;
  state.balanceRefresh = "pending";
  renderBalanceReadStatus();
  state.refreshing = true;
  renderControls();
  connection("Connecting");
  transactionStatus("Reading the ledger…");
  try {
    const saved = await readRecovery({ nid, address });
    const localPending = await validatePending(await readRecord("pending"));
    if (!current()) return;
    state.pending = localPending;
    state.receipt = receiptForDisplay(saved, localPending, { nid, address });
    renderReceipt();
    renderControls();
    const [network, head] = await Promise.all([
      fetch(apiURL(edge, "/api/network"), { cache: "no-store", credentials: "omit" }).then(readJSON),
      recover && saved.timeUTC !== null ? { nid, height: saved.height, timeUTC: saved.timeUTC }
        : fetch(apiURL(edge, `/api/head?${new URLSearchParams({ nid })}`), { cache: "no-store", credentials: "omit" }).then(readJSON),
    ]);
    if (!current()) return;
    if (network.nid !== nid || typeof network.readerID !== "string" || !network.readerID) throw new Error("The edge response does not identify the selected network and reader.");
    validateHead(head, nid);
    const snapshot = { edge, nid, address, readerID: network.readerID, height: Math.max(saved.height, head.height) };
    const balance = await signedRead(snapshot, "balance");
    if (!current()) return;
    // The head may be older than our floor. Use the timestamp of the actual
    // fixed-height answer, not the timestamp belonging to that older head.
    validateHead(balance, nid);
    if (balance.address !== address || balance.height !== snapshot.height) throw new Error("The edge response does not match the selected account and ledger height.");
    snapshot.timeUTC = balance.timeUTC;
    const formatted = formatCredits(balance.balance);
    const activity = await readTransactions(snapshot);
    if (!current()) return;
    const committed = await commitObservation(snapshot, activity, current);
    if (!current()) return;
    const pending = await validatePending(committed.pending || undefined);
    if (!current()) return;
    // Nothing from the new snapshot is presented before its durable commit.
    state.pending = pending;
    state.receipt = receiptForDisplay(committed, pending, snapshot);
    state.snapshot = { ...snapshot, refreshedAt: new Date().toISOString(), activity };
    state.recoveryReady = true;
    state.balanceRefresh = "idle";
    $("balance").textContent = formatted;
    $("ledger-height").textContent = snapshot.height.toLocaleString();
    $("ledger-time").textContent = snapshot.height === 0 ? "No transactions yet" : formatUTC(snapshot.timeUTC);
    renderBalanceReadStatus();
    renderReceipt();
    displayTransactions(state.snapshot);
    connection("Connected", "online");
    if (committed.confirmed) {
      $("payment-form").reset();
      renderCommentCount();
      showNotice(committed.receipt.status === "executed" ? "Payment executed. The signed payment is below."
        : committed.receipt.status === "outstanding" ? "Payment ordered and waiting for funds. See Outstanding in Transactions."
        : "Payment timed out without executing. See Timed out in Transactions.");
    }
    identityChannel?.postMessage({ kind: "read", nid, address, height: snapshot.height });
  } catch (error) {
    if (!current()) return;
    state.balanceRefresh = "failed";
    renderBalanceReadStatus();
    connection("Refresh unavailable", "error");
    transactionStatus("Transactions unavailable. Refresh to try again.");
    if (reportError) showError(new Error(`Could not restore your account. ${error.message}`));
  } finally {
    if (current()) { state.refreshing = false; renderControls(); }
  }
}

function transactionStatus(message) {
  $("transactions-state").hidden = false;
  $("transactions-state").textContent = message;
  $("transactions-content").hidden = true;
  $("transactions-height").textContent = "";
}

function validateHistoryRecord(record, snapshot, status) {
  const tx = record?.transaction;
  if (!tx || tx.nid !== snapshot.nid || !/^[0-9a-f]{64}$/.test(tx.sender) ||
      !/^[0-9a-f]{64}$/.test(tx.receiver) || !/^[0-9a-f]{64}$/.test(tx.nonce) ||
      !Number.isSafeInteger(tx.amount) || tx.amount <= 0 ||
      !Number.isSafeInteger(record.orderedHeight) || record.orderedHeight <= 0 || record.orderedHeight > snapshot.height) {
    throw new Error("The edge returned an invalid transaction record.");
  }
  validateComment(tx.comment ?? "");
  formatUTC(record.timeUTC);
  const deadline = canonicalUTC(tx.validUntil);
  if (status === "executed") {
    if (tx.sender !== snapshot.address && tx.receiver !== snapshot.address ||
        !Number.isSafeInteger(record.executedHeight) || record.executedHeight < record.orderedHeight || record.executedHeight > snapshot.height ||
        !Number.isSafeInteger(record.executionIndex) || record.executionIndex <= 0 || record.timedOutHeight) {
      throw new Error("The edge returned an invalid executed transaction.");
    }
  } else if (status === "timedOut") {
    if (tx.sender !== snapshot.address || record.executedHeight || record.executionIndex ||
        !Number.isSafeInteger(record.timedOutHeight) || record.timedOutHeight < record.orderedHeight || record.timedOutHeight > snapshot.height ||
        canonicalUTC(record.timedOutTimeUTC) <= deadline || canonicalUTC(record.timedOutTimeUTC) > canonicalUTC(snapshot.timeUTC)) {
      throw new Error("The edge returned an invalid timed-out transaction.");
    }
  } else if (tx.sender !== snapshot.address || record.executedHeight || record.executionIndex || record.timedOutHeight ||
      deadline < canonicalUTC(snapshot.timeUTC)) {
    throw new Error("The edge returned an invalid outstanding transaction.");
  }
}

async function readTransactions(snapshot) {
  const result = await signedRead(snapshot, "transactions");
    validateSnapshot(result, snapshot);
    if (!Array.isArray(result.executed) || !Array.isArray(result.outstanding) || !Array.isArray(result.timedOut)) throw new Error("The edge returned an invalid transaction list.");
    for (const record of result.executed) validateHistoryRecord(record, snapshot, "executed");
    for (const record of result.outstanding) validateHistoryRecord(record, snapshot, "outstanding");
    for (const record of result.timedOut) validateHistoryRecord(record, snapshot, "timedOut");
    for (let i = 1; i < result.executed.length; i++) {
      if (result.executed[i].executionIndex <= result.executed[i - 1].executionIndex) throw new Error("The edge returned transactions outside execution order.");
    }
    for (let i = 1; i < result.outstanding.length; i++) {
      if (result.outstanding[i].orderedHeight <= result.outstanding[i - 1].orderedHeight) throw new Error("The edge returned outstanding payments outside ordering order.");
    }
    for (let i = 1; i < result.timedOut.length; i++) {
      const before = result.timedOut[i - 1], after = result.timedOut[i];
      if (after.timedOutHeight < before.timedOutHeight || after.timedOutHeight === before.timedOutHeight && after.orderedHeight <= before.orderedHeight) {
        throw new Error("The edge returned timed-out payments outside timeout order.");
      }
    }
  return result;
}

function displayTransactions(snapshot) {
  const result = snapshot.activity;
  renderTransactions($("executed-transactions"), result.executed, snapshot.address, "executed");
  renderTransactions($("outstanding-transactions"), result.outstanding, snapshot.address, "outstanding");
  renderTransactions($("timed-out-transactions"), result.timedOut, snapshot.address, "timedOut");
  $("transactions-height").textContent = `Height ${snapshot.height.toLocaleString()}`;
  $("transactions-state").hidden = true;
  $("transactions-content").hidden = false;
}

function appendText(parent, tag, className, text) {
  const element = document.createElement(tag);
  element.className = className;
  element.textContent = text;
  parent.append(element);
  return element;
}

function renderTransactions(list, records, address, status) {
  const outstanding = status === "outstanding", timedOut = status === "timedOut";
  list.replaceChildren();
  if (!records.length) {
    appendText(list, "li", "transaction-empty", outstanding ? "No outstanding outgoing payments." : timedOut ? "No timed-out outgoing payments." : "No executed payments at this height.");
    return;
  }
  for (const record of records) {
    const tx = record.transaction;
    const self = tx.sender === address && tx.receiver === address;
    const outgoing = tx.sender === address;
    const item = appendText(list, "li", "transaction-item", "");
    item.dataset.status = status;
    const top = appendText(item, "div", "transaction-top", "");
    appendText(top, "span", "transaction-direction", outstanding ? "Waiting for funds" : timedOut ? "Timed out" : self ? "To yourself" : outgoing ? "Outgoing" : "Incoming");
    const sign = outstanding || timedOut || self ? "" : outgoing ? "−" : "+";
    appendText(top, "span", "transaction-amount", `${sign}${tx.amount.toLocaleString()} credits`);
    const partner = appendText(item, "p", "transaction-partner", outgoing ? "To" : "From");
    appendText(partner, "code", "", outgoing ? tx.receiver : tx.sender);
    if (tx.comment) appendText(item, "p", "transaction-comment", tx.comment);
    appendText(item, "p", "transaction-meta", `Ordered ${formatUTC(record.timeUTC)} · height ${record.orderedHeight.toLocaleString()}${status === "executed" ? ` · executed at height ${record.executedHeight.toLocaleString()}` : ""}`);
    appendText(item, "p", "transaction-meta", `Valid until ${formatUTC(tx.validUntil)}`);
    if (timedOut) appendText(item, "p", "transaction-meta", `Timed out at ledger time ${formatUTC(record.timedOutTimeUTC)} · height ${record.timedOutHeight.toLocaleString()}`);
  }
}

function showView(view) {
  state.view = view;
  $("wallet-view").hidden = view !== "wallet";
  $("transactions-view").hidden = view !== "transactions";
  $("backup-view").hidden = view !== "backup";
  for (const name of ["wallet", "transactions", "backup"]) {
    if (name === view) $(`${name}-tab`).setAttribute("aria-current", "page");
    else $(`${name}-tab`).removeAttribute("aria-current");
  }
  if (view === "transactions" && state.ready) { clearMessages(); void refreshBalance(); }
}

function canonicalTransaction(transaction) {
  return { nid: transaction.nid, sender: transaction.sender, receiver: transaction.receiver, amount: transaction.amount, nonce: transaction.nonce, comment: transaction.comment ?? "", validUntil: canonicalUTC(transaction.validUntil) };
}

function parsePaymentInput() {
  const receiver = $("receiver").value.trim().toLowerCase();
  if (!/^[0-9a-f]{64}$/.test(receiver)) throw new Error("The recipient address must contain exactly 64 hexadecimal characters.");
  const value = $("amount").value.trim();
  const amount = Number(value);
  if (!/^[0-9]+$/.test(value) || !Number.isSafeInteger(amount) || amount <= 0) {
    throw new Error("Enter a positive whole number of credits, no larger than 9,007,199,254,740,991.");
  }
  const minutes = Number($("valid-for").value);
  const now = Date.now(), deadline = now + minutes * 60_000;
  if (!Number.isFinite(minutes) || minutes <= 0 || !Number.isFinite(deadline) || deadline <= now || deadline >= Date.UTC(10000, 0, 1)) {
    throw new Error("Enter a positive validity period in minutes, within the supported date range.");
  }
  return { receiver, amount, comment: validateComment($("comment").value), validUntil: new Date(deadline).toISOString() };
}

async function createPayment() {
  const identity = state.identity, address = state.address, edgeURL = state.edgeURL;
  const snapshot = state.snapshot;
  if (!state.recoveryReady || !snapshot || snapshot.address !== address || snapshot.nid !== state.nid) {
    throw new Error("Restore your account history before starting a new payment. You can still retry a saved payment.");
  }
  const { receiver, amount, comment, validUntil } = parsePaymentInput();
  const transaction = { nid: state.nid, sender: address, receiver, amount, nonce: hex(crypto.getRandomValues(new Uint8Array(32))), comment, validUntil };
  // Sign these bytes once. The payload preserves them through every transport.
  const payload = encoder.encode(JSON.stringify(transaction));
  const signature = await crypto.subtle.sign({ name: "ECDSA", hash: "SHA-384" }, identity.privateKey, payload);
  if (signature.byteLength !== 96) throw new Error("This browser returned an unsupported signature format.");
  const payment = { payload: base64(payload), publicKey: identity.publicKey, signature: hex(signature) };
  const pending = { version: PENDING_VERSION, edgeURL, payment, transaction, body: JSON.stringify(payment), createdAt: new Date().toISOString() };
  // Claim the single pending slot before any network request. Another tab may win.
  try {
    await guardedRecords(identity.publicKey, (store, fail) => {
      const request = store.get(recoveryKey(snapshot));
      request.onsuccess = () => {
        try {
          const saved = checkedRecovery(request.result);
          if (!state.recoveryReady || state.nid !== snapshot.nid || state.address !== snapshot.address ||
              state.edgeURL !== edgeURL || saved.height > snapshot.height) {
            throw new Error("The account view changed while signing. Refresh before starting a new payment.");
          }
          store.add(pending, "pending");
        } catch (error) { fail(error); }
      };
    });
  }
  catch (error) {
    if (error.name === "ConstraintError") {
      state.pending = await readRecord("pending");
      throw new Error("Another wallet tab has a pending payment. Resolve that payment before sending a new one.");
    }
    throw new Error(`The signed payment could not be saved, so it was not sent. ${error.message}`);
  }
  state.pending = pending;
  identityChannel?.postMessage({ kind: "payment", nid: transaction.nid, address });
}

async function validatePending(pending) {
  if (pending === undefined) return null;
  const payment = pending?.payment;
  if (pending?.version !== PENDING_VERSION || !payment || payment.publicKey !== state.identity.publicKey || pending.body !== JSON.stringify(payment)) {
    throw new Error("The saved pending payment could not be validated. It has not been replaced or sent.");
  }
  normalizeEdgeURL(pending.edgeURL);
  const bytes = fromBase64(payment.payload);
  const publicKey = await crypto.subtle.importKey("raw", fromHex(payment.publicKey, 97), { name: "ECDSA", namedCurve: "P-384" }, false, ["verify"]);
  if (!await crypto.subtle.verify({ name: "ECDSA", hash: "SHA-384" }, publicKey, fromHex(payment.signature, 96), bytes)) {
    throw new Error("The saved pending payment has an invalid signature. It has not been sent.");
  }
  const tx = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(bytes));
  if (!tx || tx.sender !== state.address || !/^[0-9a-f]{64}$/.test(tx.receiver) || !/^[0-9a-f]{64}$/.test(tx.nonce) ||
      !Number.isSafeInteger(tx.amount) || tx.amount <= 0 || validateNID(tx.nid) !== tx.nid) {
    throw new Error("The saved pending transaction could not be validated. It has not been replaced or sent.");
  }
  validateComment(tx.comment ?? "");
  canonicalUTC(tx.validUntil);
  // Local display data is derived from the authenticated bytes, never trusted in
  // place of them. It is not a second transaction object on the wire.
  pending.transaction = tx;
  return pending;
}

function renderReceipt() {
  $("receipt-panel").hidden = !state.receipt;
  if (!state.receipt) return;
  const tx = state.receipt.transaction;
  if (!tx || !Number.isSafeInteger(tx.amount) || typeof tx.receiver !== "string" || typeof tx.nid !== "string") {
    $("receipt-panel").hidden = true;
    return;
  }
  $("receipt-height").hidden = !Number.isSafeInteger(state.receipt.height);
  $("receipt-height").textContent = Number.isSafeInteger(state.receipt.height) ? `Last observed at height ${state.receipt.height.toLocaleString()}` : "";
  const queued = state.receipt.status === "queued";
  const outstanding = state.receipt.status === "outstanding";
  const timedOut = state.receipt.status === "timedOut";
  $("receipt-status").textContent = queued ? "Queued for submission" : outstanding ? "Outstanding" : timedOut ? "Timed out" : state.receipt.status === "executed" ? "Executed" : "Accepted";
  $("receipt-status").dataset.status = state.receipt.status ?? "accepted";
  $("receipt-summary").textContent = `${tx.amount.toLocaleString()} credits ${queued ? "queued" : timedOut ? "not sent" : outstanding ? "accepted" : "sent"}`;
  $("receipt-status-note").hidden = !queued && !outstanding && !timedOut;
  $("receipt-status-note").textContent = queued ? "The reader has accepted forwarding work. Refresh to check ledger inclusion; this is not an execution receipt." : timedOut
    ? "Ledger time passed the signed deadline before this payment executed. It appears under Timed out in Transactions."
    : "It was waiting for funds when the edge replied. Open Transactions for its current status.";
  $("receipt-receiver").textContent = tx.receiver;
  $("receipt-network").textContent = tx.nid;
  $("receipt-comment-row").hidden = !tx.comment;
  $("receipt-comment").textContent = tx.comment ?? "";
  $("receipt-deadline-row").hidden = !tx.validUntil;
  $("receipt-deadline").textContent = tx.validUntil ? formatUTC(tx.validUntil) : "";
  $("signed-json").value = JSON.stringify(state.receipt.payment, null, 2);
}

async function transmitPending() {
  await assertCurrentIdentity(state.identity);
  // Always reload the saved payload; retries must never create a new nonce.
  const pending = await validatePending(await readRecord("pending"));
  if (!pending) { state.pending = null; throw new Error("This pending payment was already resolved in another tab. Refresh to see the latest balance."); }
  state.pending = pending;
  renderControls();
  const transaction = pending.transaction;
  if (transaction.nid !== state.nid) {
    throw new Error(`This pending payment is signed for ${transaction.nid}. Switch the Network ID back to ${transaction.nid} before retrying. Its signed data has not been changed.`);
  }
  // An edge is only a route: switching it must not change the signed payment.
  const edgeURL = state.edgeURL;
  let response;
  try {
    response = await fetch(apiURL(edgeURL, "/api/payments"), {
      method: "POST", headers: { "Content-Type": "application/json" }, credentials: "omit", body: pending.body,
    }).then(readJSON);
    if (!response.transaction ||
        JSON.stringify(canonicalTransaction(response.transaction)) !== JSON.stringify(canonicalTransaction(transaction)) ||
        response.status !== "queued") {
      throw new Error("The edge acknowledgement does not match the signed payment.");
    }
  } catch (error) {
    throw new Error(`${error.message} Your signed payment is saved. Retry the same payment to learn its result.`);
  }
  const receipt = { payment: pending.payment, transaction, status: "queued", edgeURL, acceptedAt: new Date().toISOString() };
  // Keep the exact payment available for retry until an authorized ledger read
  // observes it. A transport ACK or a reader's queued reply is not that evidence.
  const stored = await saveQueued(pending, receipt);
  // Another tab may have confirmed this payment while the request was in flight.
  // Never turn that confirmation back into a provisional queued receipt.
  if (state.identity.publicKey !== pending.payment.publicKey || state.nid !== transaction.nid || state.edgeURL !== edgeURL) return;
  if (stored) showNotice("Queued for submission. Refresh to follow its ledger status; retrying uses the same signed payment.");
  await refreshBalance();
}

async function sendPayment(isRetry) {
  if (state.busy || state.keyBusy || !state.ready) return;
  clearMessages();
  state.busy = true;
  renderControls();
  try {
    if (!isRetry) await createPayment();
    await transmitPending();
  } catch (error) { showError(error); }
  finally { state.busy = false; renderControls(); }
}

async function copyText(text, label) {
  clearMessages();
  try { await navigator.clipboard.writeText(text); showNotice(`${label} copied.`); }
  catch { showError(new Error("Copy is unavailable in this browser. Select the displayed text and copy it manually.")); }
}

let keyOperation;
let importPreview;
let downloadURL;

function keyProgress(message) {
  const stages = { calibrating: "Measuring password-guessing cost on this device…",
    deriving: "Deriving the encryption key with Argon2id…", encrypting: "Encrypting the backup…",
    decrypting: "Checking and decrypting the backup…" };
  $("key-progress").textContent = typeof message === "string" ? message : stages[message.stage] || "Working…";
}

async function runKeyOperation(work) {
  if (!state.ready || state.busy || state.keyBusy) return;
  clearMessages();
  const controller = new AbortController();
  keyOperation = controller;
  state.keyBusy = true;
  renderControls();
  try { await work(controller.signal); }
  catch (error) {
    keyProgress("");
    if (controller.signal.aborted) showNotice("Cancelled. Your browser key is unchanged.");
    else showError(error);
  } finally {
    keyOperation = null;
    state.keyBusy = Boolean(importPreview);
    $("export-password").value = "";
    $("export-password-again").value = "";
    $("import-password").value = "";
    renderControls();
  }
}

async function exportBackup(signal) {
  const identity = state.identity, address = state.address;
  const password = $("export-password").value;
  if (password !== $("export-password-again").value) throw new Error("The two backup passwords do not match.");
  await assertCurrentIdentity(identity);
  $("backup-download").hidden = true;
  const result = await DissyKeyfile.encrypt(identity, password, {
    seconds: Number($("key-cost").value), signal, onProgress: keyProgress,
  });
  signal.throwIfAborted();
  if (downloadURL) URL.revokeObjectURL(downloadURL);
  downloadURL = URL.createObjectURL(new Blob([result.text], { type: "application/json" }));
  $("download-keyfile").href = downloadURL;
  $("download-keyfile").download = `dissy-key-${address.slice(0, 12)}.json`;
  const limit = result.capped ? " The supported work limit was reached." : result.minimumLimited ? " The minimum work setting was retained." : "";
  $("backup-summary").textContent = `Encrypted backup ready for ${address.slice(0, 12)}…. Password derivation took ${(result.measuredMs / 1000).toFixed(1)} seconds here (${result.parameters.iterations} passes, 64 MiB).${limit}`;
  $("backup-download").hidden = false;
  keyProgress("Backup ready. Download the JSON file below.");
}

async function unlockBackup(signal) {
  const file = $("key-file").files[0];
  if (!file) throw new Error("Choose a JSON backup file.");
  if (file.size > 16384) throw new Error("This file is too large to be a DISSY key backup.");
  const expectedPublicKey = state.identity.publicKey;
  const result = await DissyKeyfile.decrypt(await file.text(), $("import-password").value, { signal, onProgress: keyProgress });
  signal.throwIfAborted();
  // Do not change storage until the user has seen which account this restores.
  importPreview = { identity: result.identity, address: result.address, expectedPublicKey };
  $("import-address").textContent = result.address;
  $("import-warning").textContent = result.address === state.address
    ? "This is your current account. Importing restores its signing key."
    : "This replaces the key in this browser. Export your current key first if you want to keep access to that account. Server balances and history are unchanged.";
  $("import-preview").hidden = false;
  keyProgress("File unlocked. Your browser key has not changed yet.");
}

async function confirmImport() {
  if (!importPreview || keyOperation || !state.ready) return;
  clearMessages();
  const preview = importPreview;
  $("confirm-import").disabled = true;
  $("cancel-key-operation").disabled = true;
  try {
    const address = await replaceIdentity(preview.identity, preview.expectedPublicKey);
    state.refreshVersion++;
    state.refreshing = false;
    state.identity = preview.identity;
    state.address = address;
    state.pending = null;
    state.receipt = null;
    clearBalanceSnapshot();
    $("account-address").textContent = address;
    $("public-key").textContent = state.identity.publicKey;
    $("payment-form").reset();
    renderCommentCount();
    renderReceipt();
    transactionStatus("Refresh to read this account's transactions.");
    $("backup-download").hidden = true;
    if (downloadURL) { URL.revokeObjectURL(downloadURL); downloadURL = null; }
    identityChannel?.postMessage("imported");
    showNotice("Key imported. The same account is now available in this browser.");
    void refreshBalance({ reportError: false });
  } catch (error) { showError(error); }
  finally {
    importPreview = null;
    state.keyBusy = false;
    $("import-preview").hidden = true;
    $("key-file").value = "";
    $("confirm-import").disabled = false;
    $("cancel-key-operation").disabled = false;
    keyProgress("");
    renderControls();
  }
}

$("export-form").addEventListener("submit", event => { event.preventDefault(); void runKeyOperation(exportBackup); });
$("import-form").addEventListener("submit", event => { event.preventDefault(); void runKeyOperation(unlockBackup); });
$("confirm-import").addEventListener("click", () => void confirmImport());
$("cancel-key-operation").addEventListener("click", () => {
  if (keyOperation) { keyOperation.abort(); return; }
  importPreview = null;
  state.keyBusy = false;
  $("import-preview").hidden = true;
  keyProgress("");
  renderControls();
});

$("settings-toggle").addEventListener("click", () => {
  const open = $("settings-panel").hidden;
  $("settings-panel").hidden = !open;
  $("settings-toggle").setAttribute("aria-expanded", String(open));
});
$("settings-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  if (state.busy || state.keyBusy) return;
  clearMessages();
  try {
    const edgeURL = normalizeEdgeURL($("edge-url").value.trim()), nid = validateNID($("network-id").value);
    localStorage.setItem(SETTINGS_KEY, JSON.stringify({ edgeURL, nid }));
    state.edgeURL = edgeURL;
    state.nid = nid;
    renderSettings();
    showNotice(state.pending ? `Connection saved. Retrying will use this edge. The pending payment remains signed for ${state.pending.transaction.nid}.` : "Connection saved.");
    if (state.ready) await refreshBalance();
  } catch (error) { showError(error); }
});
$("wallet-tab").addEventListener("click", () => showView("wallet"));
$("transactions-tab").addEventListener("click", () => showView("transactions"));
$("backup-tab").addEventListener("click", () => showView("backup"));
$("comment").addEventListener("input", renderCommentCount);
$("payment-form").addEventListener("submit", (event) => { event.preventDefault(); void sendPayment(false); });
$("retry-payment").addEventListener("click", () => void sendPayment(true));
$("refresh-balance").addEventListener("click", () => { clearMessages(); void refreshBalance(); });
$("copy-address").addEventListener("click", () => void copyText(state.address, "Address"));
$("copy-bundle").addEventListener("click", () => void copyText(JSON.stringify(state.receipt.payment), "Signed bundle"));

function registerReadOnlyWalletTool() {
  const modelContext = navigator.modelContext || document.modelContext;
  if (typeof modelContext?.registerTool !== "function") return;
  try {
    const registration = modelContext.registerTool({
      name: "wallet_status",
      description: "Read the course wallet's public address, selected network and edge, and currently displayed balance. Does not sign or send payments.",
      inputSchema: { type: "object", properties: {}, additionalProperties: false },
      annotations: { readOnlyHint: true },
      execute: async (input, options = {}) => {
        // This read is synchronous: no abort listeners or ongoing work remain.
        options.signal?.throwIfAborted();
        if (input && (typeof input !== "object" || Array.isArray(input) || Object.keys(input).length)) {
          throw new Error("wallet_status takes no arguments.");
        }
        return { content: [{ type: "text", text: JSON.stringify({ address: state.address || null, nid: state.nid, edgeURL: state.edgeURL, displayedBalance: $("balance").textContent, height: state.snapshot?.height ?? null, timeUTC: state.snapshot?.timeUTC ?? null, balanceRefresh: state.balanceRefresh, balanceReadAt: state.snapshot?.refreshedAt ?? null, balanceReader: state.snapshot?.edge ?? null, view: state.view }) }] };
      },
    });
    Promise.resolve(registration).catch(() => {});
  } catch { /* This optional, read-only integration does not affect the wallet. */ }
}

async function start() {
  try {
    if (!isSecureContext || !crypto.subtle || !globalThis.indexedDB) {
      throw new Error("Open this wallet over HTTPS in a browser that supports Web Crypto and IndexedDB.");
    }
    await loadSettings();
    if (typeof BroadcastChannel === "function") {
      identityChannel = new BroadcastChannel("dissy-wallet-key");
      identityChannel.onmessage = (event) => {
        if (event.data === "imported") {
          invalidateWallet("The key was imported in another wallet tab. Reload to use that account.");
        } else if (event.data?.nid === state.nid && event.data.address === state.address &&
            (event.data.kind === "payment" || event.data.height > (state.snapshot?.height ?? -1))) {
          // Notification improves the display. Transactional checks, rather
          // than message arrival, enforce the floor and the single pending slot.
          state.recoveryReady = false;
          state.refreshVersion++;
          state.refreshing = false;
          state.balanceRefresh = "failed";
          renderBalanceReadStatus();
          renderControls();
          showNotice("Another wallet tab has newer payment information. Refresh before starting a new payment.");
        }
      };
    }
    await loadOrCreateIdentity();
    $("account-address").textContent = state.address;
    $("public-key").textContent = state.identity.publicKey;
    state.pending = await validatePending(await readRecord("pending"));
    state.receipt = receiptForDisplay(await readRecovery({ nid: state.nid, address: state.address }), state.pending, state);
    renderReceipt();
    renderCommentCount();
    state.ready = true;
    renderControls();
    void requestStorageRetention();
    await refreshBalance({ recover: true });
  } catch (error) {
    connection("Wallet unavailable", "error");
    if (!state.identity) $("account-address").textContent = "Your signing key is unavailable.";
    showError(error);
  }
}

async function requestStorageRetention() {
  let retained = false;
  try {
    retained = await navigator.storage?.persisted?.() || await navigator.storage?.persist?.();
  } catch { /* Denial does not weaken the strict transaction durability request. */ }
  $("storage-note").textContent = retained
    ? "Persistent browser storage is enabled. Clearing site data still removes this key and saved payment information."
    : "This browser may automatically remove site data. Keep a key backup; it does not include pending payments or your saved read height.";
}

registerReadOnlyWalletTool();
void start();
