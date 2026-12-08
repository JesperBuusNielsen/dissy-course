"use strict";
const endpoint = "/crash-board/api/";
const $ = id => document.getElementById(id);
let csrf = "", unlocked = false, refreshing = false;
const busy = new Set(), cards = new Map();
const states = {running: "Running", paused: "Paused", stopped: "Stopped", unknown: "Unknown"};

function tell(message, error = false) {
  $("notice").textContent = message;
  $("notice").classList.toggle("error", error);
}
async function api(path, payload) {
  const options = {credentials: "same-origin", cache: "no-store", headers: {}};
  if (payload !== undefined) {
    options.method = "POST";
    options.headers["Content-Type"] = "application/json";
    options.headers["X-CSRF-Token"] = csrf;
    options.body = JSON.stringify(payload);
  }
  const response = await fetch(endpoint + path, options);
  const value = await response.json();
  if (!response.ok) {
    if (response.status === 401 && path !== "login") setSession({unlocked: false});
    throw new Error(value.error || "The request could not be completed.");
  }
  return value;
}
function setSession(value) {
  unlocked = Boolean(value.unlocked); csrf = value.csrf || "";
  $("lock-status").textContent = unlocked ? "Controls unlocked" : "View only";
  $("lock-status").classList.toggle("unlocked", unlocked);
  $("unlock-toggle").hidden = unlocked;
  $("lock-button").hidden = !unlocked;
  if (unlocked) $("login-form").hidden = true;
  updateButtons();
}
function makeCard(id, role) {
  const node = document.createElement("article");
  node.className = "node"; node.dataset.state = "unknown";
  node.innerHTML = '<div class="node-head"><h2></h2><span class="state">Unknown</span></div><p class="height">—</p><p class="height-label"></p><p class="observation observed"></p><p class="observation ledger"></p><p class="stale"></p><div class="controls"></div>';
  node.querySelector("h2").textContent = id;
  node.querySelector(".height-label").textContent = role === "reader" ? "Last returned quorum height" : "Durable ledger height";
  for (const action of ["crash", "recover", "pause", "resume"]) {
    const button = document.createElement("button");
    button.className = action; button.textContent = action[0].toUpperCase() + action.slice(1);
    button.dataset.action = action; button.disabled = true;
    button.setAttribute("aria-label", button.textContent + " " + id);
    button.addEventListener("click", () => act(id, action));
    node.querySelector(".controls").append(button);
  }
  $(role === "reader" ? "readers" : "banks").append(node);
  cards.set(id, node);
  return node;
}
function updateButtons() {
  for (const [id, node] of cards) {
    const state = node.dataset.state;
    for (const button of node.querySelectorAll("button")) {
      const action = button.dataset.action;
      const appropriate = state === "unknown" || (action === "recover" ? state === "stopped" : action === "pause" ? state === "running" : action === "resume" ? state === "paused" : state !== "stopped");
      button.disabled = !unlocked || busy.has(id) || !appropriate;
      button.title = !unlocked ? "Unlock controls to use this button" : "";
    }
  }
}
function formatTime(value) {
  if (!value) return "";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "" : date.toISOString().replace("T", " ").replace(/\.\d{3}Z$/, " UTC");
}
function render(value) {
  $("network").textContent = value.nid;
  const readers = value.nodes.filter(node => node.role === "reader").length;
  const banks = value.nodes.length - readers;
  $("intro").textContent = `${banks} bank servers · ${readers} ${readers === 1 ? "reader" : "readers"}`;
  document.body.classList.toggle("group-bank", banks === 7);
  for (const [id, card] of cards) {
    if (!value.nodes.some(node => node.id === id)) { card.remove(); cards.delete(id); }
  }
  for (const status of value.nodes) {
    const node = cards.get(status.id) || makeCard(status.id, status.role);
    node.dataset.state = states[status.state] ? status.state : "unknown";
    node.querySelector(".state").textContent = states[node.dataset.state];
    node.querySelector(".height").textContent = status.height == null ? "—" : String(status.height);
    node.querySelector(".observed").textContent = status.observedAt ? "Observed " + formatTime(status.observedAt) : "No height observed yet";
    node.querySelector(".ledger").textContent = status.ledgerTime ? "Ledger " + formatTime(status.ledgerTime) : "";
    node.querySelector(".stale").textContent = status.stale ? "Last observation · not current" : (status.error || "");
    node.querySelector(".stale").title = status.error || "";
  }
  updateButtons();
  if (value.walletURL) { $("wallet-link").href = value.walletURL; $("wallet-link").hidden = false; }
  if (value.readerURLs?.length && !$("address-list").children.length) {
    $("reader-addresses").hidden = false;
    for (const link of value.readerURLs) {
      const row = document.createElement("div"); row.className = "address-row";
      const label = document.createElement("strong"); label.textContent = link.id;
      const address = document.createElement("code"); address.textContent = link.url;
      const button = document.createElement("button"); button.textContent = "Copy address";
      button.addEventListener("click", async () => {
        try { await navigator.clipboard.writeText(link.url); tell(link.id + " address copied."); }
        catch { tell("Copy the displayed reader address manually.", true); }
      });
      row.append(label, address, button); $("address-list").append(row);
    }
  }
  $("updated").textContent = "Board refreshed " + new Date().toLocaleTimeString();
}
async function refresh() {
  if (refreshing) return;
  refreshing = true;
  try { render(await api("status")); }
  catch (error) {
    $("updated").textContent = "Board unavailable · showing earlier observations";
    for (const node of cards.values()) {
      node.dataset.state = "unknown"; node.querySelector(".state").textContent = "Unknown";
      node.querySelector(".stale").textContent = "Last observation · not current";
    }
    updateButtons();
  } finally { refreshing = false; }
}
async function act(id, action) {
  if (!unlocked || busy.has(id)) return;
  busy.add(id); updateButtons(); tell(`${id}: ${action} requested…`);
  try {
    await api("action", {id, action});
    const description = {crash: "process killed", recover: "recovery started", pause: "process paused", resume: "process resumed"};
    tell(`${id}: ${description[action]}.`);
  } catch (error) { tell(error.message, true); }
  finally { busy.delete(id); await refresh(); updateButtons(); }
}
$("unlock-toggle").addEventListener("click", () => {
  $("login-form").hidden = !$("login-form").hidden;
  if (!$("login-form").hidden) $("password").focus();
});
$("login-form").addEventListener("submit", async event => {
  event.preventDefault();
  const password = $("password").value; $("password").value = "";
  const button = event.submitter; button.disabled = true;
  try { setSession(await api("login", {password})); tell("Controls unlocked. Viewing this board remains public."); }
  catch (error) { tell(error.message, true); }
  finally { button.disabled = false; }
});
$("lock-button").addEventListener("click", async () => {
  try { await api("logout", {}); setSession({unlocked: false}); tell("Controls locked."); }
  catch (error) { tell(error.message, true); }
});
$("refresh").addEventListener("click", refresh);
api("session").then(setSession).catch(() => setSession({unlocked: false}));
refresh();
setInterval(() => { if (!document.hidden) refresh(); }, 2000);
document.addEventListener("visibilitychange", () => { if (!document.hidden) refresh(); });
