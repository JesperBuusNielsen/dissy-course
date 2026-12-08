import {
  arrangeActors,
  buildCausalLayout,
  createLayoutState,
  endpointKey,
  layout,
  messageKey,
  occurrenceKey,
  pruneLostHistory,
  transferKey,
} from "./timeline-model.js";
import { createRunConnection } from "./run-connection.js";
import { createPersistenceRefresh } from "./persistence-refresh.js";
import { actorControlState, bodyPresentation, decodingWarningMarkers } from "./presentation.js";
import { arrowSegments, receiverGapY } from "./arrow-geometry.js";
import { fitTimelineViewport } from "./timeline-viewport.js";
import { decisionKey, decisionLabel, decisionPayload, decisionStillOpen, emulatorRow, emulatorTransfers, freeEmulatorLabelY, hasDeliveryArrow, oldestDecisionFor, oldestEnabledDecision, parseDecisionValue, projectEmulatorActors, resetAutomaticLabelY } from "./emulator-view.js";

const SVG_NS = "http://www.w3.org/2000/svg";

const diagram = document.querySelector("#diagram");
const timelineScroll = document.querySelector(".timeline-scroll");
const labels = document.querySelector("#labels");
const empty = document.querySelector("#empty");
const summary = document.querySelector("#summary");
const notice = document.querySelector("#notice");
const failureBanner = document.querySelector("#failure");
const failureMessage = document.querySelector("#failure-message");
const breakdownBanner = document.querySelector("#breakdown");
const breakdownMessage = document.querySelector("#breakdown-message");
const expiredBanner = document.querySelector("#expired");
const gameCard = document.querySelector("#game");
const gameTitle = document.querySelector("#game-title");
const gameExplanation = document.querySelector("#game-explanation");
const gameProgress = document.querySelector("#game-progress");
const gameFeedback = document.querySelector("#game-feedback");
const challengeLabel = document.querySelector("#challenge-label");
const certificateLink = document.querySelector("#challenge-certificate");
const connection = document.querySelector("#connection");
const verboseToggle = document.querySelector("#verbose");
const autoStepToggle = document.querySelector("#auto-step");
const recoveryToggle = document.querySelector("#recovery");
const recoverySetting = document.querySelector("#recovery-setting");
const recoveryHelp = document.querySelector("#recovery-help");
const globalTimeToggle = document.querySelector("#global-time");
const partySpacing = document.querySelector("#party-spacing");
const partySpacingValue = document.querySelector("#party-spacing-value");
const showBaseToggle = document.querySelector("#show-base");
const foldEmulatorsToggle = document.querySelector("#fold-emulators");
const messageColours = document.querySelector("#message-colours");
const messageColourOptions = document.querySelector("#message-colour-options");
const resetButton = document.querySelector("#reset");
const instructionDialog = document.querySelector("#instruction-dialog");
const instructionForm = document.querySelector("#instruction-form");
const instructionEndpoint = document.querySelector("#instruction-endpoint");
const instructionTo = document.querySelector("#instruction-to");
const instructionMID = document.querySelector("#instruction-mid");
const instructionBody = document.querySelector("#instruction-body");
const instructionHelp = document.querySelector("#instruction-help");
const instructionCancel = document.querySelector("#instruction-cancel");
const instructionSilent = document.querySelector("#instruction-silent");
const instructionSend = document.querySelector("#instruction-send");
const decisionDialog = document.querySelector("#decision-dialog");
const emulatorChoices = document.querySelector("#emulator-choices");
const emulatorChoiceButtons = document.querySelector("#emulator-choice-buttons");
const decisionForm = document.querySelector("#decision-form");
const decisionEndpoint = document.querySelector("#decision-endpoint");
const decisionKind = document.querySelector("#decision-kind");
const decisionFormat = document.querySelector("#decision-format");
const decisionBody = document.querySelector("#decision-body");
const decisionHelp = document.querySelector("#decision-help");
const decisionCancel = document.querySelector("#decision-cancel");
const AUTOPLAY_LIMIT = 100;
const AUTOPLAY_INTERVAL_MS = 90;
const MESSAGE_PALETTE = [
  "#0072b2",
  "#d55e00",
  "#009e73",
  "#e69f00",
  "#cc79a7",
  "#56b4e9",
  "#4d4d4d",
  "#b28b00",
];

let snapshot = null;
let busy = false;
let layoutRunID = "";
let layoutState = createLayoutState();
let diagramViewport = null;
let activeDrag = null;
let dragFrame = 0;
let pendingDragPosition = null;
let suppressedClickBead = null;
let autoplayRunning = false;
let autoplayPaused = false;
let autoplayRemaining = AUTOPLAY_LIMIT;
let autoplayGeneration = 0;
let lastAutoplayEndpoint = "";
let controlledActor = null;
let editedDecision = null;
let emulatorProjection = "";
let challengeViewRunID = "";
let explorerViewLoaded = false;
const suspendedAutoplayParties = new Set();
const runConnection = createRunConnection({ onExpired: showExpired });
const persistenceRefresh = createPersistenceRefresh({
  current: () => runConnection.expired ? null : snapshot,
  blocked: () => busy || Boolean(activeDrag) || runConnection.expired,
  async load() {
    const response = await runConnection.request("/api/snapshot", { cache: "no-store" });
    if (!response.ok) throw new Error(`Snapshot failed: ${response.status}`);
    return response.json();
  },
  apply(next) {
    render(next);
    scheduleAutoplay();
  },
  onError(error) {
    if (!runConnection.expired) notice.textContent = error.message;
  },
});
const viewState = loadViewState();

function lecturePlaying() {
  return Boolean(snapshot?.lecturePlayback?.running);
}

showBaseToggle.checked = viewState.showBase;
foldEmulatorsToggle.checked = viewState.foldEmulators;
verboseToggle.checked = viewState.verbose;
autoStepToggle.checked = viewState.autoStep;
globalTimeToggle.checked = viewState.globalTime;
partySpacing.value = String(viewState.partyGap);
partySpacingValue.value = String(viewState.partyGap);
document.body.classList.toggle("quiet", !viewState.verbose);

function showExpired() {
  autoplayPaused = true;
  autoplayGeneration++;
  closeInstructionDialog();
  closeDecisionDialog();
  if (activeDrag) finishDrag({ preventDefault() {} });
  expiredBanner.hidden = false;
  document.querySelector("#timeline").inert = true;
  messageColours.inert = true;
  for (const control of document.querySelectorAll(".controls input, .controls button")) control.disabled = true;
  connection.textContent = "Expired";
  connection.className = "connection error";
  notice.textContent = "This interaction has expired.";
}

function svg(tag, attributes = {}, text = "") {
  const node = document.createElementNS(SVG_NS, tag);
  for (const [name, value] of Object.entries(attributes)) {
    node.setAttribute(name, String(value));
  }
  if (text) node.textContent = text;
  return node;
}

// Keep the line, label, and endpoint controls under the same display rule,
// even though they live in separate drawing layers. No protocol state is read
// or changed by a focus toggle, and every bead stays in the layout model.
function communicationLayers(from, to, ...layers) {
  return layers.map(layer => {
    const group = svg("g", {
      class: "party-communication",
      "data-parties": JSON.stringify([...new Set([from, to].filter(Boolean))]),
    });
    layer.append(group);
    return group;
  });
}

function applyPartyFocus() {
  for (const group of diagram.querySelectorAll(".party-communication")) {
    const parties = JSON.parse(group.dataset.parties);
    const dimmed = parties.length > 0 && parties.every(party => viewState.dimmedParties.has(party));
    group.classList.toggle("party-dimmed", dimmed);
    if (dimmed) group.setAttribute("aria-hidden", "true");
    else group.removeAttribute("aria-hidden");
    for (const control of group.querySelectorAll("[tabindex]")) {
      control.dataset.focusTabindex ??= control.getAttribute("tabindex");
      control.setAttribute("tabindex", dimmed ? "-1" : control.dataset.focusTabindex);
    }
  }
}

// A dim copy of a shared IO bead may still have an event handler. Block it
// even if it receives focus programmatically, rather than via Tab or a mouse.
for (const type of ["click", "pointerdown", "keydown"]) {
  diagram.addEventListener(type, event => {
    if (!event.target.closest(".party-dimmed")) return;
    event.preventDefault();
    event.stopImmediatePropagation();
  }, true);
}

function numericMap(entries) {
  const result = new Map();
  if (!Array.isArray(entries)) return result;
  for (const entry of entries) {
    if (!Array.isArray(entry) || entry.length !== 2 || typeof entry[0] !== "string" || !Number.isFinite(entry[1])) continue;
    result.set(entry[0], entry[1]);
  }
  return result;
}

function pointMap(entries) {
  const result = new Map();
  if (!Array.isArray(entries)) return result;
  for (const entry of entries) {
    if (!Array.isArray(entry) || entry.length !== 2 || typeof entry[0] !== "string") continue;
    const point = entry[1];
    if (!Number.isFinite(point?.x) || !Number.isFinite(point?.y)) continue;
    result.set(entry[0], { x: point.x, y: point.y, ...(point.autoY ? { autoY: true } : {}) });
  }
  return result;
}

function stringSet(entries) {
  if (!Array.isArray(entries)) return new Set();
  return new Set(entries.filter(entry => typeof entry === "string"));
}

function integerMap(entries) {
  const result = new Map();
  if (!Array.isArray(entries)) return result;
  for (const entry of entries) {
    if (!Array.isArray(entry) || entry.length !== 2 || typeof entry[0] !== "string" || !Number.isInteger(entry[1])) continue;
    result.set(entry[0], entry[1]);
  }
  return result;
}

function loadViewState(key = "dissy-view", initial = {}) {
  const defaults = { showBase: true, foldEmulators: false, verbose: true, autoStep: false, globalTime: false, partyGap: layout.partyGap, colouredMIDs: new Set(), midColours: new Map(), dimmedParties: new Set(), ...initial };
  try {
    const saved = JSON.parse(sessionStorage.getItem(key) ?? "{}");
    if (saved?.version >= 1 && typeof saved.showBase === "boolean") defaults.showBase = saved.showBase;
    if (saved?.version >= 2) {
      if (typeof saved.verbose === "boolean") defaults.verbose = saved.verbose;
      defaults.colouredMIDs = stringSet(saved.colouredMIDs);
      defaults.midColours = integerMap(saved.midColours);
    }
    if (saved?.version >= 3 && typeof saved.globalTime === "boolean") defaults.globalTime = saved.globalTime;
    if (saved?.version >= 4 && Number.isFinite(saved.partyGap)) defaults.partyGap = Math.max(24, Math.min(300, saved.partyGap));
    if (saved?.version >= 5 && typeof saved.autoStep === "boolean") defaults.autoStep = saved.autoStep;
    if (saved?.version >= 6 && typeof saved.foldEmulators === "boolean") defaults.foldEmulators = saved.foldEmulators;
    if (saved?.version >= 7) defaults.dimmedParties = stringSet(saved.dimmedParties);
  } catch {
    // Fall through to the default view.
  }
  return defaults;
}

function saveViewState() {
  try {
    const key = snapshot?.challenge ? `dissy-challenge-view:${snapshot.runID}`
      : snapshot?.viewDefaults ? explorerViewKey() : "dissy-view";
    sessionStorage.setItem(key, JSON.stringify({
      version: 7,
      showBase: viewState.showBase,
      foldEmulators: viewState.foldEmulators,
      verbose: viewState.verbose,
      autoStep: viewState.autoStep,
      globalTime: viewState.globalTime,
      partyGap: viewState.partyGap,
      colouredMIDs: [...viewState.colouredMIDs],
      midColours: [...viewState.midColours],
      dimmedParties: [...viewState.dimmedParties],
    }));
  } catch {
    // A usable diagram does not depend on browser storage being available.
  }
}

function explorerViewKey() {
  // A portal launch has its own URL; reset keeps that URL, unlike runID.
  return `dissy-explorer-view:${location.pathname}:${JSON.stringify(snapshot.viewDefaults)}`;
}

function isBaseActor(actor) {
  return actor.endpoint.sid === "/base";
}

function executionStopped() {
  return Boolean(snapshot?.failure || snapshot?.breakdown);
}

function resetAutoplayBurst() {
  autoplayGeneration++;
  autoplayPaused = false;
  autoplayRemaining = AUTOPLAY_LIMIT;
}

function shouldAutoplay(actor) {
  // Apply to every current actor, including children created during replay.
  // Emulator decisions are deliveries and remain the user's choice.
  if (viewState.autoStep) return !actor.emulated;
  // Hidden Nature must keep progressing: after a crash its replay may be
  // needed before any visible actor can resume, or even reappear.
  if (!viewState.showBase && isBaseActor(actor)) return true;
  return !suspendedAutoplayParties.has(actor.endpoint.party) && layoutState.autoplay.has(endpointKey(actor.endpoint));
}

function prepareRunLayout(runID) {
  if (layoutRunID === runID) return;
  layoutRunID = runID;
  suspendedAutoplayParties.clear();
  let savedState = {};
  try {
    const saved = JSON.parse(sessionStorage.getItem(`dissy-layout:${runID}`) ?? "{}");
    if (saved?.version === 2) savedState = { positions: numericMap(saved.positions) };
    if (saved?.version === 3) savedState = { positions: numericMap(saved.positions) };
    if (saved?.version === 4) savedState = {
      positions: numericMap(saved.positions),
      autoplay: stringSet(saved.autoplay),
    };
    if (saved?.version === 5 || saved?.version === 6) savedState = {
      positions: numericMap(saved.positions),
      labelOffsets: pointMap(saved.labelOffsets),
      autoplay: stringSet(saved.autoplay),
      compactTypes: saved.version === 6 && saved.compactTypes === true,
    };
  } catch {
    savedState = {};
  }
  layoutState = createLayoutState(savedState);
  diagramViewport = null;
  timelineScroll.scrollLeft = 0;
  lastAutoplayEndpoint = "";
  resetAutoplayBurst();
}

function saveRunLayout() {
  if (!layoutRunID) return;
  try {
    sessionStorage.setItem(`dissy-layout:${layoutRunID}`, JSON.stringify({
      version: 6,
      positions: [...layoutState.positions],
      labelOffsets: [...layoutState.labelOffsets],
      autoplay: [...layoutState.autoplay],
      compactTypes: layoutState.compactTypes,
    }));
  } catch {
    // A usable diagram does not depend on browser storage being available.
  }
}

function bodyLabel(event) {
  return bodyPresentation(event, viewState.verbose).text;
}

function sendMIDs(actors) {
  const seen = new Set();
  const mids = [];
  for (const actor of actors) {
    for (const item of actor.history) {
      if (item.event.kind !== "send" || seen.has(item.event.mid)) continue;
      seen.add(item.event.mid);
      mids.push(item.event.mid);
    }
  }
  return mids;
}

function ensureMIDColours(mids) {
  let changed = false;
  for (const mid of mids) {
    if (viewState.midColours.has(mid)) continue;
    viewState.midColours.set(mid, viewState.midColours.size % MESSAGE_PALETTE.length);
    changed = true;
  }
  return changed;
}

function midColourIndex(mid) {
  const stored = viewState.midColours.get(mid) ?? 0;
  return ((stored % MESSAGE_PALETTE.length) + MESSAGE_PALETTE.length) % MESSAGE_PALETTE.length;
}

function messagePresentation(mid) {
  if (!viewState.colouredMIDs.has(mid)) return null;
  const index = midColourIndex(mid);
  return {
    colour: MESSAGE_PALETTE[index],
    marker: `url(#arrow-mid-${index})`,
  };
}

function drawMessageColourControls(mids) {
  const changed = ensureMIDColours(mids);
  const ordered = [...mids].sort((left, right) =>
    viewState.midColours.get(left) - viewState.midColours.get(right) || left.localeCompare(right));
  messageColours.hidden = mids.length === 0;
  messageColourOptions.replaceChildren(...ordered.map(mid => {
    const label = document.createElement("label");
    label.className = "mid-colour-toggle";
    const input = document.createElement("input");
    input.type = "checkbox";
    input.checked = viewState.colouredMIDs.has(mid);
    input.setAttribute("aria-label", `Use colour for MID ${mid}`);
    input.addEventListener("change", () => {
      if (input.checked) viewState.colouredMIDs.add(mid);
      else viewState.colouredMIDs.delete(mid);
      saveViewState();
      render(snapshot);
    });
    const swatch = document.createElement("span");
    swatch.className = "mid-colour-swatch";
    swatch.style.backgroundColor = messagePresentation(mid)?.colour
      ?? MESSAGE_PALETTE[midColourIndex(mid)];
    swatch.setAttribute("aria-hidden", "true");
    const name = document.createElement("code");
    name.textContent = mid;
    label.append(input, swatch, name);
    return label;
  }));
  if (changed) saveViewState();
}

function instructionCandidates(actor) {
  const endpoint = actor.endpoint;
  const pending = new Set(snapshot.outgoing.map(event => messageKey({
    sid: event.from.sid,
    from: event.from.party,
    to: event.to.party,
    mid: event.mid,
  })));
  return snapshot.openListens
    .filter(listen => listen.sid === endpoint.sid && listen.from === endpoint.party && !pending.has(messageKey(listen)))
    .sort((left, right) => left.to.localeCompare(right.to) || left.mid.localeCompare(right.mid));
}

function replaceSelectOptions(select, values) {
  select.replaceChildren(...values.map(value => {
    const option = document.createElement("option");
    option.value = value;
    option.textContent = value;
    return option;
  }));
}

function updateInstructionMIDs() {
  if (!controlledActor) return;
  const mids = [...new Set(instructionCandidates(controlledActor)
    .filter(candidate => candidate.to === instructionTo.value)
    .map(candidate => candidate.mid))];
  replaceSelectOptions(instructionMID, mids);
  instructionSend.disabled = mids.length === 0;
}

function openInstructionDialog(actor) {
  if (runConnection.expired || busy || executionStopped() || instructionDialog.open || decisionDialog.open || !actor.controlled) return;
  autoplayGeneration++;
  controlledActor = actor;
  const receivers = [...new Set(instructionCandidates(actor).map(candidate => candidate.to))];
  instructionEndpoint.textContent = `${actor.endpoint.party} ${actor.endpoint.sid}`;
  replaceSelectOptions(instructionTo, receivers);
  updateInstructionMIDs();
  instructionBody.value = "";
  instructionSilent.disabled = !actor.stepable;
  instructionHelp.textContent = receivers.length === 0
    ? "No unsent message currently matches an open listen."
    : "Receiver and MID are restricted to currently open listens.";
  instructionDialog.showModal();
  requestAnimationFrame(() => (receivers.length === 0 ? instructionSilent : instructionBody).focus());
}

function closeInstructionDialog() {
  if (instructionDialog.open) instructionDialog.close();
  controlledActor = null;
}

function closeDecisionDialog() {
  if (decisionDialog.open) decisionDialog.close();
  editedDecision = null;
}

function chooseEmulatorDecision(decision) {
  if (runConnection.expired || busy || executionStopped() || decisionDialog.open || instructionDialog.open) return;
  if (!decision.arbitrary) {
    void perform("/api/decision", decisionPayload(decision));
    return;
  }
  autoplayGeneration++;
  editedDecision = { decision, revision: snapshot.revision };
  decisionKind.textContent = `${decision.owedTo?.length ? "Required" : "Optional"} emulator choice`;
  decisionEndpoint.textContent = hasDeliveryArrow(decision)
    ? `${decisionLabel(decision)} · ${decision.from.party} → ${decision.to.party}` : decisionLabel(decision);
  document.querySelector("#decision-submit").textContent = hasDeliveryArrow(decision) ? "Deliver output" : "Select";
  decisionFormat.value = typeof decision.body === "string" ? "string" : "json";
  decisionBody.value = typeof decision.body === "string" ? decision.body : JSON.stringify(decision.body, null, 2);
  decisionHelp.textContent = "Choose any JSON value, or cancel to leave this choice open.";
  decisionDialog.showModal();
  requestAnimationFrame(() => decisionBody.focus());
}

function drawArrowDefinitions() {
  const defs = svg("defs");
  const arrows = [["arrow-message", "#236d79"], ["arrow-local", "#8b67a8"], ["arrow-muted", "#66858c"]];
  MESSAGE_PALETTE.forEach((colour, index) => arrows.push([`arrow-mid-${index}`, colour]));
  for (const [id, color] of arrows) {
    const marker = svg("marker", { id, viewBox: "0 0 10 10", refX: 9, refY: 5, markerWidth: 6, markerHeight: 6, orient: "auto-start-reverse" });
    marker.append(svg("path", { d: "M 0 0 L 10 5 L 0 10 z", fill: color }));
    defs.append(marker);
  }
  // A double chevron denotes one emulator output, rather than one network send.
  for (const [id, color] of [["arrow-emulator", "#236d79"], ...MESSAGE_PALETTE.map((color, index) => [`arrow-emulator-${index}`, color])]) {
    const marker = svg("marker", { id, viewBox: "0 0 12 10", refX: 11, refY: 5, markerWidth: 8, markerHeight: 7, orient: "auto-start-reverse" });
    marker.append(svg("path", { d: "M 1 1 L 5 5 L 1 9 M 6 1 L 10 5 L 6 9", fill: "none", stroke: color, "stroke-width": 1.5 }));
    defs.append(marker);
  }
  diagram.append(defs);
}

function arrowLabelWidth(mid, body) {
  return Math.max(46, Math.max(mid.length, body.length) * 6.25 + 16);
}

function drawArrowLabel(layer, x, y, mid, event, className, options = {}) {
  const presentation = bodyPresentation(event, viewState.verbose);
  const body = presentation.text;
  const { onClick = null, accessibleLabel = `${mid}: ${body}`, dragKey = null, hideMID = false } = options;
  const lines = [];
  if (!hideMID || presentation.midOnly) lines.push({ className: "message-mid", text: mid });
  if (body !== "") lines.push({ className: "message-body", text: body });
  if (lines.length === 0) return;
  const width = Math.max(46, Math.max(...lines.map(line => line.text.length)) * 6.25 + 16);
  const height = lines.length === 1 ? 24 : 36;
  const group = svg("g", {
    class: `message-label ${className}`,
    transform: `translate(${x - width / 2} ${y - height / 2})`,
    tabindex: onClick || dragKey ? 0 : -1,
    role: onClick ? "button" : "img",
    "aria-label": accessibleLabel,
  });
  group.append(svg("title", {}, `${accessibleLabel}\n${presentation.json}`));
  group.append(svg("rect", { width, height }));
  const text = svg("text", { x: width / 2, y: lines.length === 1 ? 15 : 13, "text-anchor": "middle" });
  lines.forEach((line, index) => text.append(svg("tspan", {
    class: line.className,
    x: width / 2,
    ...(index === 0 ? {} : { dy: 14 }),
  }, line.text)));
  group.append(text);
  if (onClick) {
    group.addEventListener("click", () => {
      if (dragKey && suppressedClickBead === `middle:${dragKey}`) return;
      onClick();
    });
    group.addEventListener("keydown", event => {
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        onClick();
      }
    });
  }
  if (dragKey) bindLabelDrag(group, x, y, dragKey);
  layer.append(group);
}

function pointerDiagramPoint(event) {
  const transform = diagram.getScreenCTM();
  if (!transform) return { x: layout.left, y: layout.top };
  const point = diagram.createSVGPoint();
  point.x = event.clientX;
  point.y = event.clientY;
  const diagramPoint = point.matrixTransform(transform.inverse());
  return { x: diagramPoint.x, y: diagramPoint.y };
}

function setBeadPosition(beadID, x, persist = false) {
  if (!snapshot || !Number.isFinite(x)) return;
  render(snapshot, { id: beadID, x });
  if (persist) saveRunLayout();
}

function applyPendingDrag() {
  dragFrame = 0;
  if (!activeDrag || pendingDragPosition === null) return;
  const position = pendingDragPosition;
  pendingDragPosition = null;
  if (activeDrag.kind === "bead") {
    setBeadPosition(activeDrag.beadID, position.x);
    return;
  }
  layoutState.labelOffsets.get(activeDrag.labelKey).y = position.y - activeDrag.origin.y;
  layoutState.labelOffsets.get(activeDrag.labelKey).autoY = false;
  render(snapshot, { id: activeDrag.beadID, x: position.x });
}

function moveDrag(event) {
  if (!activeDrag) return;
  activeDrag.clientPointer = { clientX: event.clientX, clientY: event.clientY };
  const pointer = pointerDiagramPoint(event);
  if (Math.hypot(pointer.x - activeDrag.startPointer.x, pointer.y - activeDrag.startPointer.y) > 2) activeDrag.moved = true;
  if (!activeDrag.moved) return;
  event.preventDefault();
  pendingDragPosition = {
    x: activeDrag.startPosition.x + pointer.x - activeDrag.startPointer.x,
    y: activeDrag.startPosition.y + pointer.y - activeDrag.startPointer.y,
  };
  if (!dragFrame) dragFrame = requestAnimationFrame(applyPendingDrag);
}

function finishDrag(event) {
  if (!activeDrag) return;
  const drag = activeDrag;
  const { moved } = drag;
  if (dragFrame) cancelAnimationFrame(dragFrame);
  dragFrame = 0;
  if (moved && pendingDragPosition !== null) {
    if (drag.kind === "bead") {
      render(snapshot, { id: drag.beadID, x: pendingDragPosition.x });
    } else {
      layoutState.labelOffsets.get(drag.labelKey).y = pendingDragPosition.y - drag.origin.y;
      layoutState.labelOffsets.get(drag.labelKey).autoY = false;
      render(snapshot, { id: drag.beadID, x: pendingDragPosition.x });
    }
  }
  pendingDragPosition = null;
  activeDrag = null;
  diagram.classList.remove("dragging");
  window.removeEventListener("pointermove", moveDrag);
  window.removeEventListener("pointerup", finishDrag);
  window.removeEventListener("pointercancel", finishDrag);
  if (!moved) {
    scheduleAutoplay();
    return;
  }

  event.preventDefault();
  if (drag.beadID) {
    suppressedClickBead = drag.beadID;
    window.setTimeout(() => {
      if (suppressedClickBead === drag.beadID) suppressedClickBead = null;
    }, 0);
  }
  render(snapshot);
  saveRunLayout();
  scheduleAutoplay();
}

function beginDrag(event, beadID, beadX) {
  if (event.button !== 0 || activeDrag) return;
  const pointer = pointerDiagramPoint(event);
  activeDrag = {
    kind: "bead",
    beadID,
    startPosition: { x: beadX, y: pointer.y },
    startPointer: pointer,
    clientPointer: { clientX: event.clientX, clientY: event.clientY },
    moved: false,
  };
  startDragListeners();
}

function beginLabelDrag(event, labelKey, x, y) {
  if (event.button !== 0 || activeDrag) return;
  event.stopPropagation();
  const offset = layoutState.labelOffsets.get(labelKey) ?? { x: 0, y: 0 };
  activeDrag = {
    kind: "middle",
    beadID: `middle:${labelKey}`,
    labelKey,
    origin: { x: x - offset.x, y: y - offset.y },
    startPosition: { x, y },
    startPointer: pointerDiagramPoint(event),
    clientPointer: { clientX: event.clientX, clientY: event.clientY },
    moved: false,
  };
  startDragListeners();
}

function startDragListeners() {
  diagram.classList.add("dragging");
  window.addEventListener("pointermove", moveDrag, { passive: false });
  window.addEventListener("pointerup", finishDrag, { passive: false });
  window.addEventListener("pointercancel", finishDrag, { passive: false });
}

function bindLabelDrag(node, x, y, labelKey) {
  node.classList.add("label-draggable");
  node.setAttribute("data-label", labelKey);
  node.addEventListener("pointerdown", event => beginLabelDrag(event, labelKey, x, y));
  node.addEventListener("keydown", event => {
    if (!["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown"].includes(event.key)) return;
    event.preventDefault();
    const distance = event.shiftKey ? 24 : 8;
    const offset = layoutState.labelOffsets.get(labelKey) ?? { x: 0, y: 0 };
    const change = {
      ArrowLeft: { x: -distance, y: 0 },
      ArrowRight: { x: distance, y: 0 },
      ArrowUp: { x: 0, y: -distance },
      ArrowDown: { x: 0, y: distance },
    }[event.key];
    offset.y += change.y;
    offset.autoY = false;
    render(snapshot, { id: `middle:${labelKey}`, x: x + change.x });
    saveRunLayout();
    requestAnimationFrame(() => [...diagram.querySelectorAll(`[data-label="${CSS.escape(labelKey)}"]`)]
      .find(candidate => !candidate.closest(".party-dimmed"))?.focus());
  });

}

function focusBead(beadID) {
  requestAnimationFrame(() => {
    for (const candidate of diagram.querySelectorAll("[data-bead]")) {
      if (candidate.dataset.bead === beadID && !candidate.closest(".party-dimmed")) {
        candidate.focus();
        break;
      }
    }
  });
}

function bindBeadDrag(node, x, beadID) {
  node.classList.add("bead-draggable");
  node.setAttribute("data-bead", beadID);
  node.addEventListener("pointerdown", event => beginDrag(event, beadID, x));
  node.addEventListener("keydown", event => {
    if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
    event.preventDefault();
    const direction = event.key === "ArrowLeft" ? -1 : 1;
    setBeadPosition(beadID, x + direction * (event.shiftKey ? 24 : 8), true);
    focusBead(beadID);
  });
}

function drawDragHandle(layer, x, y, beadID, label, className = "") {
  if (!beadID) return;
  const grouped = className.split(" ").some(name => name === "receive-bead" || name === "send-bead");
  const handle = svg(grouped ? "g" : "circle", {
    class: `bead-handle ${className} ${activeDrag?.beadID === beadID ? "active" : ""}`,
    ...(grouped ? {} : { cx: x, cy: y, r: className === "horizon-bead" ? 5 : 7 }),
    tabindex: 0,
    role: "slider",
    "aria-label": `${label}; drag horizontally`,
    "aria-valuenow": Math.round(x),
    "data-bead": beadID,
  });
  handle.append(svg("title", {}, `${label}; drag horizontally`));
  if (grouped) {
    handle.append(svg("circle", { class: "bead-hit-area", cx: x, cy: y, r: 15 }));
    handle.append(svg("circle", { class: "bead-handle-visible", cx: x, cy: y, r: 7 }));
  }
  handle.addEventListener("pointerdown", event => beginDrag(event, beadID, x));
  handle.addEventListener("keydown", event => {
    if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
    event.preventDefault();
    const direction = event.key === "ArrowLeft" ? -1 : 1;
    setBeadPosition(beadID, x + direction * (event.shiftKey ? 24 : 8), true);
    focusBead(beadID);
  });
  handle.addEventListener("dblclick", event => {
    event.preventDefault();
    event.stopPropagation();
    layoutState.positions.delete(beadID);
    saveRunLayout();
    render(snapshot);
  });
  layer.append(handle);
}

function renderGameProgress(milestones = []) {
  gameProgress.replaceChildren();
  gameProgress.hidden = milestones.length === 0;
  for (const milestone of milestones) {
    const item = document.createElement("li");
    item.classList.toggle("complete", milestone.complete);
    const mark = document.createElement("span");
    mark.className = "game-progress-mark";
    mark.setAttribute("aria-hidden", "true");
    mark.textContent = milestone.complete ? "✓" : "□";
    const text = document.createElement("span");
    text.textContent = milestone.label;
    const status = document.createElement("span");
    status.className = "game-progress-status";
    status.textContent = milestone.complete ? " (Complete)" : " (Not yet)";
    text.append(status);
    item.append(mark, text);
    gameProgress.append(item);
  }
}

function render(nextSnapshot, move = null) {
  if (runConnection.expired) return;
  const focusedParty = document.activeElement?.closest(".party-focus")?.querySelector("input")?.dataset.party;
  nextSnapshot = { ...nextSnapshot, visualTransfers: emulatorTransfers(nextSnapshot) };
  pruneLostHistory(snapshot, nextSnapshot, layoutState);
  snapshot = nextSnapshot;
  if ((snapshot.challenge && challengeViewRunID !== snapshot.runID)
      || (!snapshot.challenge && snapshot.viewDefaults && !explorerViewLoaded)) {
    challengeViewRunID = snapshot.runID;
    explorerViewLoaded = true;
    // Start with this activity's teaching view. Later snapshots, refresh and
    // ordinary reset retain the user's choices, independently of other runs.
    const initial = snapshot.challenge || {
      ...snapshot.viewDefaults, colouredMIDs: stringSet(snapshot.viewDefaults.colouredMIDs),
    };
    const key = snapshot.challenge ? `dissy-challenge-view:${snapshot.runID}` : explorerViewKey();
    Object.assign(viewState, loadViewState(key, initial));
    showBaseToggle.checked = viewState.showBase;
    verboseToggle.checked = viewState.verbose;
    autoStepToggle.checked = viewState.autoStep;
    foldEmulatorsToggle.checked = viewState.foldEmulators;
    globalTimeToggle.checked = viewState.globalTime;
    partySpacing.value = String(viewState.partyGap);
    partySpacingValue.value = String(viewState.partyGap);
  }
  prepareRunLayout(snapshot.runID);
  const previousLeft = diagramViewport?.left ?? null;
  const previousScroll = timelineScroll.scrollLeft;
  const dragPointerBefore = activeDrag ? pointerDiagramPoint(activeDrag.clientPointer) : null;
  recoverySetting.hidden = !snapshot.recoveryEnabled || Boolean(snapshot.challenge) || Boolean(snapshot.lecturePlayback);
  document.querySelector("#recovery-label").textContent = snapshot.crashEnabled ? "Crash recovery" : "Manual persistence";
  document.querySelector("#crash-help").hidden = !snapshot.crashEnabled;
  recoveryToggle.checked = Boolean(snapshot.manualPersistence);
  recoveryToggle.disabled = executionStopped() || busy;
  autoStepToggle.disabled = lecturePlaying();
  recoveryHelp.hidden = !snapshot.manualPersistence;
  failureBanner.hidden = !snapshot.failure;
  failureMessage.textContent = snapshot.failure || "";
  breakdownBanner.hidden = !snapshot.breakdown;
  breakdownMessage.textContent = snapshot.breakdown || "";
  gameCard.hidden = !snapshot.game;
  gameCard.classList.toggle("won", Boolean(snapshot.game?.won));
  gameCard.classList.toggle("challenge-card", Boolean(snapshot.challenge));
  challengeLabel.hidden = !snapshot.challenge;
  challengeLabel.textContent = snapshot.challenge ? `Challenge · ${snapshot.challenge.id}` : "";
  gameTitle.textContent = snapshot.challenge?.title || (snapshot.game?.won ? "Goal reached!" : "Learning activity");
  gameExplanation.textContent = snapshot.game?.explanation || "";
  renderGameProgress(snapshot.game?.progress);
  gameFeedback.textContent = snapshot.game?.feedback || "";
  certificateLink.hidden = !(snapshot.challenge?.certificateURL && snapshot.game?.won);
  certificateLink.href = snapshot.challenge?.certificateURL || "#";
  resetButton.textContent = snapshot.challenge ? "Start again" : "Reset run";
  if (executionStopped()) {
    autoplayPaused = true;
    closeInstructionDialog();
    closeDecisionDialog();
  } else if (editedDecision && !decisionStillOpen(snapshot, editedDecision.decision)) {
    closeDecisionDialog();
    notice.textContent = "That emulator offer is no longer open.";
  }
  document.body.classList.toggle("quiet", !viewState.verbose);
  diagram.replaceChildren();
  labels.replaceChildren();
  drawArrowDefinitions();

  // Always compute the complete causal model. Folding and hiding Nature only
  // change which rows carry those same beads; they never change their order.
  const causal = buildCausalLayout(snapshot, layoutState, move, {
    timeMode: viewState.globalTime ? "global" : "local",
    compactTypes: !viewState.verbose,
  });
  const { visibleActors, projectedActors, rowEndpoints } = projectEmulatorActors(snapshot.actors, viewState);
  const emulatorMIDs = snapshot.visualTransfers.map(transfer => transfer.decision.mid);
  drawMessageColourControls([...new Set([...sendMIDs(visibleActors), ...emulatorMIDs])]);
  const arranged = arrangeActors(visibleActors, viewState.partyGap);
  const actorRows = arranged.rows.filter(row => row.type === "actor");
  const rowByEndpoint = new Map(actorRows.map(row => [endpointKey(row.actor.endpoint), row]));
  for (const [endpoint, visibleEndpoint] of rowEndpoints) rowByEndpoint.set(endpoint, rowByEndpoint.get(visibleEndpoint));
  const right = Math.max(930, causal.extent + layout.right);
  const left = previousLeft ?? 0;
  const width = Math.max(right - left, timelineScroll.clientWidth);
  diagram.setAttribute("width", width);
  diagram.setAttribute("height", arranged.height);
  diagram.setAttribute("viewBox", `${left} 0 ${width} ${arranged.height}`);
  labels.style.height = `${arranged.height}px`;
  empty.hidden = visibleActors.length !== 0;

  const background = svg("g");
  const edges = svg("g");
  const effects = svg("g");
  const actions = svg("g");
  const contents = svg("g");
  contents.append(edges, effects, actions);
  diagram.append(background, contents);

  for (const row of arranged.rows) {
    if (row.type === "party") {
      const label = document.createElement("div");
      label.className = `party-label ${row.corrupted ? "corrupted" : ""}`;
      label.style.top = `${row.y}px`;
      const focusLabel = document.createElement("label");
      focusLabel.className = "party-focus";
      focusLabel.title = `Highlight arrows to or from ${row.party}`;
      const focus = document.createElement("input");
      focus.type = "checkbox";
      focus.dataset.party = row.party;
      focus.checked = !viewState.dimmedParties.has(row.party);
      focus.setAttribute("aria-label", `Highlight arrows to or from ${row.party}`);
      focus.addEventListener("change", () => {
        if (focus.checked) viewState.dimmedParties.delete(row.party);
        else viewState.dimmedParties.add(row.party);
        saveViewState();
        applyPartyFocus();
      });
      focusLabel.append(focus, document.createTextNode(row.party));
      label.append(focusLabel);
      if (snapshot.manualPersistence && !snapshot.challenge) {
        const party = snapshot.parties.find(candidate => candidate.id === row.party);
        const controls = document.createElement("span");
        controls.className = "party-recovery-controls";
        const persist = document.createElement("button");
        persist.type = "button";
        persist.className = "persist-button";
        persist.textContent = party?.persisting ? "💾 Persisting…" : "💾 Persist";
        persist.title = `Persist all actors of ${row.party}`;
        persist.disabled = busy || executionStopped() || !party?.dirty || party.persisting || party.replaying;
        persist.addEventListener("click", () => perform("/api/persist", { party: row.party }));
        controls.append(persist);
        if (snapshot.crashEnabled) {
          const crash = document.createElement("button");
          crash.type = "button";
          crash.className = "crash-button";
          crash.textContent = "Crash";
          crash.title = `Crash ${row.party} and replay its persisted history`;
          crash.disabled = busy || executionStopped();
          crash.addEventListener("click", () => perform("/api/crash", { party: row.party }));
          controls.append(crash);
        }
        label.append(controls);
      }
      labels.append(label);
      background.append(svg("line", { class: "party-separator", x1: left, y1: row.y + 13, x2: right, y2: row.y + 13 }));
      continue;
    }

    const { actor } = row;
    const controls = actorControlState(actor);
    const sessionLabel = document.createElement("div");
    sessionLabel.className = `session-label ${actor.controlled ? "controlled" : ""}`;
    sessionLabel.style.top = `${row.y}px`;
    const depth = actor.endpoint.sid.split("/").filter(Boolean).length - 1;
    sessionLabel.style.paddingLeft = `${Math.max(0, depth) * 14}px`;
    const sidLabel = document.createElement("span");
    sidLabel.textContent = actor.endpoint.sid;
    const protocolLabel = document.createElement("small");
    protocolLabel.textContent = controls.replaying ? `${actor.protocol} · replay ${actor.replayPosition}/${actor.persisted}` : actor.retired ? `${actor.protocol} · retired` : actor.emulated ? `${actor.protocol} · emulator` : actor.controlled ? `${actor.protocol} · manual` : actor.protocol;
    sessionLabel.append(sidLabel, protocolLabel);
    labels.append(sessionLabel);

    background.append(svg("line", {
      class: actor.failed ? "failed-line" : "timeline-line",
      x1: causal.start.get(endpointKey(actor.endpoint)),
      y1: row.y,
      x2: controls.stopped ? causal.end.get(endpointKey(actor.endpoint)) + layout.beadGap : right - 42,
      y2: row.y,
    }));

    for (const group of causal.histories.get(endpointKey(actor.endpoint)) ?? []) {
      if (group.kind === "activation") {
        drawChildEffects(effects, row.y, actor, group, causal);
        drawChoiceRecords(effects, row.y, actor, group, causal);
      }
    }
    drawInstructionEvents(effects, row.y, actor, causal);

    const actorID = endpointKey(actor.endpoint);
    const actorInfo = causal.actors.get(actorID);
    const autoplayEnabled = !executionStopped() && !lecturePlaying() && controls.mayAutoplay && shouldAutoplay(actor);
    if (controls.mayAutoplay) {
      drawAutoplayAction(
        actions,
        causal.autoplay.get(actorID),
        row.y,
        actor.endpoint,
        actorInfo.autoplayID,
        autoplayEnabled,
      );
    }
    if (snapshot.manualPersistence) drawPersistenceMarker(actions, causal.persisted.get(actorID), row.y, actor);
    const playX = causal.play.get(actorID);
    if (actor.retired && controls.stopped) {
      drawTerminationMarker(actions, actor.emulated ? causal.horizon.get(actorID) : playX, row.y, actor.endpoint, actor.emulated ? actorInfo.horizonID : actorInfo.headID, "Retired");
    } else if (actor.emulated) {
      // Its open decisions are the only progress controls.
    } else if (actor.terminated && controls.stopped) {
      drawTerminationMarker(actions, playX, row.y, actor.endpoint, actorInfo.headID);
    } else if (executionStopped()) {
      drawStepPlaceholder(actions, playX, row.y, actor, actorInfo.headID);
    } else if (!actor.failed) {
      if (controls.mayStep) drawStepAction(actions, playX, row.y, actor, actor.replaying ? null : actorInfo.headID, !autoplayEnabled && !lecturePlaying());
      else drawStepPlaceholder(actions, playX, row.y, actor, actor.replaying ? null : actorInfo.headID);
    }
    if (!(actor.emulated && actor.retired)) {
      drawDragHandle(
        actions,
        causal.horizon.get(endpointKey(actor.endpoint)),
        row.y,
        actorInfo.horizonID,
        `${actor.endpoint.party} ${actor.endpoint.sid} horizon`,
        "horizon-bead",
      );
    }
  }

  attachRowCoordinates(projectedActors, rowByEndpoint);
  const occurrences = collectOccurrences(projectedActors, causal);
  const listens = locateListens(rowByEndpoint, causal);
  const labelledBeads = new Set([...causal.middles.values()].flatMap(middle => [middle.sourceID, middle.targetID]));
  drawLocalEdges(edges, effects, occurrences, labelledBeads);
  drawMessages(edges, effects, occurrences, listens, snapshot, causal, arranged.rows);
  const drawnChoices = drawEmulatorTransfers(edges, effects, actions, snapshot, causal, arranged.rows, rowByEndpoint);
  drawOtherEmulatorChoices((snapshot.emulatorDecisions ?? []).filter(choice => !drawnChoices.has(decisionKey(choice))));
  if (viewState.verbose) drawListens(actions, listens, snapshot);
  for (const actor of projectedActors) drawDecodingWarnings(actions, actor._rowY, actor, causal);
  applyPartyFocus();
  if (focusedParty) [...labels.querySelectorAll(".party-focus input")]
    .find(input => input.dataset.party === focusedParty)?.focus({ preventScroll: true });
  fitDiagramContents(contents, right, arranged.height, previousLeft, previousScroll);
  if (activeDrag && dragPointerBefore) {
    // Scroll compensation normally cancels the viewBox shift. Rebase any
    // residual change (including vertical fitting or browser scroll clamping)
    // so the next pointer event cannot jump the bead.
    const pointerAfter = pointerDiagramPoint(activeDrag.clientPointer);
    activeDrag.startPointer.x += pointerAfter.x - dragPointerBefore.x;
    activeDrag.startPointer.y += pointerAfter.y - dragPointerBefore.y;
  }
  if (causal.stateChanged) saveRunLayout();

  const hasCorruption = visibleActors.some(actor => actor.corrupted);
  const stepCount = visibleActors.filter(actor =>
    actor.stepable && !actor.failed && (!hasCorruption || !actor.corrupted)).length;
  const stepDescription = hasCorruption ? `${stepCount} honest stepable` : `${stepCount} stepable`;
  const deliverableCount = snapshot.deliverable.filter(message => viewState.showBase || message.sid !== "/base").length;
  const visibility = viewState.showBase ? `${visibleActors.length} actors` : `${visibleActors.length} visible actors`;
  const choices = snapshot.emulatorDecisions?.length ? ` · ${snapshot.emulatorDecisions.length} choices` : "";
  const quiescence = snapshot.persistencePending ? " · persisting" : snapshot.quiescent ? " · whole run quiescent" : "";
  const lecture = lecturePlaying() ? " · lecture playback" : snapshot.lecturePlayback && !executionStopped() ? " · lecture complete" : "";
  summary.textContent = `${visibility} · ${stepDescription} · ${deliverableCount} deliverable${choices}${quiescence} · action ${snapshot.position}${lecture}`;
  persistenceRefresh.schedule();
  connection.textContent = executionStopped() ? "Execution stopped" : "Connected";
  connection.className = executionStopped() ? "connection error" : "connection online";
}

// Fit actual beads, labels and hit targets, excluding the background lines:
// including those lines would grow the canvas by its padding on every render.
function fitDiagramContents(contents, right, height, previousLeft, scrollLeft) {
  const bounds = contents.getBBox();
  for (const line of diagram.querySelectorAll(".timeline-line, .failed-line")) {
    const start = Number(line.getAttribute("x1"));
    if (start < bounds.x) {
      bounds.width += bounds.x - start;
      bounds.x = start;
    }
  }
  diagramViewport = fitTimelineViewport(bounds, {
    right, height, viewportWidth: timelineScroll.clientWidth, previousLeft, scrollLeft,
  });
  const fitted = diagramViewport;
  diagram.setAttribute("width", fitted.width);
  diagram.setAttribute("height", fitted.height);
  diagram.setAttribute("viewBox", `${fitted.left} ${fitted.top} ${fitted.width} ${fitted.height}`);
  timelineScroll.scrollLeft = fitted.scrollLeft;
  for (const line of diagram.querySelectorAll(".party-separator")) {
    line.setAttribute("x1", fitted.left);
    line.setAttribute("x2", fitted.right);
  }
  labels.style.height = `${fitted.height}px`;
  for (const label of labels.children) {
    label.style.top = `${Number.parseFloat(label.style.top) - fitted.top}px`;
  }
}

function drawPersistenceMarker(layer, x, y, actor) {
  if (!Number.isFinite(x)) return;
  const marker = svg("g", { class: "persist-marker", transform: `translate(${x} ${y})`, role: "img", "aria-label": `${actor.endpoint.party} ${actor.endpoint.sid}: ${actor.persisted} persisted history records` });
  marker.append(svg("title", {}, "Persisted frontier: recorded events to the right are volatile. Open Listen anchors mark future receives, not past Listen calls."));
  marker.append(svg("line", { x1: 0, y1: -14, x2: 0, y2: 14 }));
  marker.append(svg("rect", { x: -12, y: -11, width: 24, height: 22, rx: 4 }));
  marker.append(svg("text", { x: 0, y: 5, "text-anchor": "middle" }, "💾"));
  layer.append(marker);
}

function drawDecodingWarnings(layer, y, actor, causal) {
  const markers = decodingWarningMarkers(actor.history,
    item => causal.positions.get(occurrenceKey(actor, item)),
    causal.play.get(endpointKey(actor.endpoint)));
  for (const { x, title } of markers) {
    if (!Number.isFinite(x)) continue;
    const marker = svg("g", {
      class: "decoding-warning",
      transform: `translate(${x} ${y + 24})`,
      tabindex: 0, role: "img", "aria-label": title,
    });
    marker.append(svg("title", {}, title));
    marker.append(svg("line", { x1: 0, y1: -17, x2: 0, y2: -9 }));
    marker.append(svg("circle", { cx: 0, cy: 0, r: 9 }));
    marker.append(svg("text", { x: 0, y: 4, "text-anchor": "middle" }, "!"));
    layer.append(marker);
  }
}

function drawInstructionEvents(effectsLayer, y, actor, causal) {
  for (const group of causal.histories.get(endpointKey(actor.endpoint)) ?? []) {
    if (group.kind !== "ingress" || group.item.event.kind !== "instruction") continue;
    const item = group.item;
    const event = item.event;
    const [layer] = communicationLayers(actor.endpoint.party, event.to.party, effectsLayer);
    const x = causal.positions.get(occurrenceKey(actor, item));
    const beadID = causal.beadByOccurrence.get(occurrenceKey(actor, item));
    const description = `Student instruction: send ${event.mid} to ${event.to.party}: ${bodyLabel(event)}`;
    const marker = svg("g", {
      class: "instruction-event",
      transform: `translate(${x} ${y})`,
      tabindex: 0,
      role: "img",
      "aria-label": description,
    });
    marker.append(svg("title", {}, description));
    marker.append(svg("circle", { cx: 0, cy: 0, r: 9 }));
    marker.append(svg("path", { d: "M -4 -3 L 0 0 L -4 3 M 0 -3 L 4 0 L 0 3" }));
    marker.append(svg("text", { x: 13, y: -6 }, `to ${event.to.party}`));
    marker.append(svg("text", { x: 13, y: 7 }, `${event.mid} ${bodyLabel(event)}`));
    bindBeadDrag(marker, x, beadID);
    layer.append(marker);
  }
}

function drawChoiceRecords(effectsLayer, y, actor, group, causal) {
  for (const item of group.effects) {
    if (item.event.kind !== "choice") continue;
    const event = item.event;
    const x = causal.positions.get(occurrenceKey(actor, item));
    const beadID = causal.beadByOccurrence.get(occurrenceKey(actor, item));
    const presentation = bodyPresentation(event, viewState.verbose);
    const label = presentation.text ? `${event.cid}: ${presentation.text}` : event.cid;
    const description = `Choice ${event.cid}: ${presentation.json}`;
    const [layer] = communicationLayers(actor.endpoint.party, actor.endpoint.party, effectsLayer);
    const marker = svg("g", {
      class: `choice-bead ${activeDrag?.beadID === beadID ? "active" : ""}`,
      transform: `translate(${x} ${y})`,
      tabindex: 0, role: "slider",
      "aria-label": `${description}; drag horizontally`,
      "aria-valuenow": Math.round(x),
    });
    marker.append(svg("title", {}, `${description}\nRecorded local value; drag to move the bead.`));
    marker.append(svg("circle", { class: "choice-hit-area", cx: 0, cy: 0, r: 16 }));
    marker.append(svg("path", { class: "choice-diamond", d: "M 0 -10 L 10 0 L 0 10 L -10 0 Z" }));
    marker.append(svg("text", { x: 0, y: -19, "text-anchor": "middle" }, label));
    bindBeadDrag(marker, x, beadID);
    marker.addEventListener("dblclick", event => {
      event.preventDefault();
      event.stopPropagation();
      layoutState.positions.delete(beadID);
      saveRunLayout();
      render(snapshot);
    });
    layer.append(marker);
  }
}

function drawChildEffects(layer, y, actor, group, causal) {
  group.effects.forEach(item => {
    if (item.event.kind !== "type" && item.event.kind !== "retire") return;
    if (item.event.kind === "type" && !viewState.verbose) return;
    const x = causal.positions.get(occurrenceKey(actor, item));
    const markerY = y - 19;
    const event = item.event;
    const child = event.to.sid.split("/").at(-1);
    const name = event.kind === "retire" ? `Retire ${child}` : `${child}:${event.protocol}`;
    const description = event.kind === "retire" ? name : `Type ${name}`;
    const type = svg("g", { class: "type-effect", "aria-label": description, role: "img" });
    type.append(svg("title", {}, description));
    type.append(svg("line", { x1: x, y1: y, x2: x, y2: markerY + 4 }));
    type.append(svg("path", { d: `M ${x} ${markerY - 4} L ${x + 4} ${markerY} L ${x} ${markerY + 4} L ${x - 4} ${markerY} z` }));
    type.append(svg("text", { x: x + 8, y: markerY + 3 }, name));
    layer.append(type);
    drawDragHandle(
      layer,
      x,
      y,
      causal.beadByOccurrence.get(occurrenceKey(actor, item)),
      description,
    );
  });
}

function drawAutoplayAction(layer, x, y, endpoint, beadID, enabled) {
  const endpointID = endpointKey(endpoint);
  const state = enabled ? autoplayPaused ? "paused" : "on" : "off";
  const description = executionStopped() ? "Execution stopped" : lecturePlaying() ? "Server lecture playback" : viewState.autoStep
    ? enabled ? "Auto step enabled" : "Auto step keeps emulator deliveries manual"
    : `${enabled ? "Disable" : "Enable"} autoplay`;
  const action = svg("g", {
    class: `autoplay-action ${state}`,
    transform: `translate(${x} ${y})`,
    tabindex: 0,
    role: "button",
    "aria-label": `${description} for ${endpoint.party} ${endpoint.sid}`,
    "aria-pressed": enabled,
    "aria-disabled": executionStopped() || viewState.autoStep || lecturePlaying(),
  });
  action.append(svg("title", {}, viewState.autoStep && !executionStopped() ? `${description}. Turn off Auto step to control autoplay separately.` : description));
  action.append(svg("circle", { cx: 0, cy: 0, r: 11 }));
  action.append(svg("path", { d: "M -6 -5 L 0 0 L -6 5 z M 0 -5 L 6 0 L 0 5 z" }));
  const invoke = () => {
    if (beadID && suppressedClickBead === beadID) {
      suppressedClickBead = null;
      return;
    }
    toggleAutoplay(endpointID);
  };
  action.addEventListener("click", invoke);
  action.addEventListener("keydown", event => {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      invoke();
    }
  });
  bindBeadDrag(action, x, beadID);
  layer.append(action);
}

function appendPlayControl(control) {
  control.append(svg("circle", { class: "control-face", cx: 0, cy: 0, r: 12 }));
  control.append(svg("path", { class: "play-glyph", d: "M -3 -5 L 6 0 L -3 5 z" }));
}

function appendDevilControl(control) {
  control.append(svg("path", {
    class: "devil-horns",
    d: "M -8 -8 C -13 -11 -14 -16 -11 -20 C -10 -15 -7 -13 -4 -12 z M 8 -8 C 13 -11 14 -16 11 -20 C 10 -15 7 -13 4 -12 z",
  }));
  control.append(svg("circle", { class: "control-face", cx: 0, cy: 0, r: 12 }));
  control.append(svg("path", { class: "devil-brows", d: "M -7 -4 L -2 -2 M 7 -4 L 2 -2" }));
  control.append(svg("circle", { class: "devil-eyes", cx: -4, cy: 0, r: 1.5 }));
  control.append(svg("circle", { class: "devil-eyes", cx: 4, cy: 0, r: 1.5 }));
  control.append(svg("path", { class: "devil-smile", d: "M -6 4 Q 0 9 6 4" }));
}

function appendStepControl(control, controlled) {
  if (controlled) appendDevilControl(control);
  else appendPlayControl(control);
}

function drawStepAction(layer, x, y, actor, beadID, interactive = true) {
  const { endpoint } = actor;
  const controlled = actor.controlled && !actor.replaying;
  const action = svg("g", {
    class: `step-action ${actor.replaying ? "replay-action" : ""} ${controlled ? "controlled" : ""} ${interactive ? "" : "automatic"}`,
    transform: `translate(${x} ${y})`,
    tabindex: interactive ? 0 : -1,
    role: interactive ? "button" : "img",
    "aria-label": interactive
      ? controlled ? `Control ${endpoint.party} ${endpoint.sid}` : `${actor.replaying ? "Replay" : "Step"} ${endpoint.party} ${endpoint.sid}`
      : `Autoplay HEAD for ${endpoint.party} ${endpoint.sid}`,
  });
  action.append(svg("title", {}, interactive ? controlled ? "Choose corrupt action" : actor.replaying ? "Replay the next recorded action" : "Step" : "Controlled by autoplay"));
  appendStepControl(action, controlled);
  if (interactive) {
    const invoke = () => controlled ? openInstructionDialog(actor) : perform("/api/step", { endpoint });
    action.addEventListener("click", () => {
      if (beadID && suppressedClickBead === beadID) {
        suppressedClickBead = null;
        return;
      }
      invoke();
    });
    action.addEventListener("keydown", event => {
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        invoke();
      }
    });
    if (beadID) bindBeadDrag(action, x, beadID);
  }
  layer.append(action);
}

function drawStepPlaceholder(layer, x, y, actor, beadID) {
  const { endpoint } = actor;
  const controlled = actor.controlled && !actor.replaying && !executionStopped();
  const description = executionStopped() ? "Execution stopped" : actor.replaying ? "Replay complete for this actor; waiting for the rest of its party" : "Waiting for new ingress";
  const marker = svg("g", {
    class: `step-placeholder ${controlled ? "controlled" : ""}`,
    transform: `translate(${x} ${y})`,
    tabindex: 0,
    role: controlled ? "button" : "img",
    "aria-label": controlled
      ? `Control ${endpoint.party} ${endpoint.sid}`
      : `${endpoint.party} ${endpoint.sid}: ${description.toLowerCase()}`,
  });
  marker.append(svg("title", {}, controlled ? "Choose corrupt action" : description));
  appendStepControl(marker, controlled);
  if (controlled) {
    const invoke = () => {
      if (beadID && suppressedClickBead === beadID) {
        suppressedClickBead = null;
        return;
      }
      openInstructionDialog(actor);
    };
    marker.addEventListener("click", invoke);
    marker.addEventListener("keydown", event => {
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        invoke();
      }
    });
  }
  if (beadID) bindBeadDrag(marker, x, beadID);
  layer.append(marker);
}

function drawTerminationMarker(layer, x, y, endpoint, beadID, status = "Terminated") {
  const marker = svg("g", {
    class: "termination-marker",
    transform: `translate(${x} ${y})`,
    tabindex: 0,
    role: "img",
    "aria-label": `${endpoint.party} ${endpoint.sid} is ${status.toLowerCase()}`,
  });
  marker.append(svg("title", {}, status));
  marker.append(svg("circle", { cx: 0, cy: 0, r: 12 }));
  marker.append(svg("path", { d: "M -4 -4 L 4 4 M 4 -4 L -4 4" }));
  bindBeadDrag(marker, x, beadID);
  layer.append(marker);
}

function collectOccurrences(actors, causal) {
  const sends = new Map();
  const receives = new Map();
  const localEffects = new Map();
  const localIngress = new Map();

  for (const actor of actors) {
    for (const group of causal.histories.get(endpointKey(actor.endpoint)) ?? []) {
      const y = actor._rowY;
      if (group.kind === "activation") {
        let sendSlot = 0;
        for (let index = 0; index < group.effects.length; index++) {
          const item = group.effects[index];
          const event = { ...item.event, pretty: item.pretty };
          const x = causal.positions.get(occurrenceKey(actor, item));
          if (event.kind === "send") {
            const key = messageKey({ sid: event.from.sid, from: event.from.party, to: event.to.party, mid: event.mid });
            const beadID = causal.beadByOccurrence.get(occurrenceKey(actor, item));
            sends.set(key, { event, x, y, slot: sendSlot++, beadID });
            if (event.from.party === event.to.party) localEffects.set(`receive|${transferKey(event)}`, { event, x, y, beadID });
          }
          if (event.kind === "input" || event.kind === "output") {
            const beadID = causal.beadByOccurrence.get(occurrenceKey(actor, item));
            localEffects.set(beadID, {
              event,
              x,
              y,
              beadID,
            });
          }
        }
      } else {
        const event = { ...group.item.event, pretty: group.item.pretty };
        const x = causal.positions.get(occurrenceKey(actor, group.item));
        if (event.kind === "receive") {
          const beadID = causal.beadByOccurrence.get(occurrenceKey(actor, group.item));
          receives.set(messageKey({ sid: event.from.sid, from: event.from.party, to: event.to.party, mid: event.mid }), { event, x, y, beadID });
          if (event.from.party === event.to.party) localIngress.set(`receive|${transferKey(event)}`, { event, x, y, beadID });
        }
        if (event.kind === "input" || event.kind === "output") {
          const beadID = causal.beadByOccurrence.get(occurrenceKey(actor, group.item));
          const sourceHere = event.from.sid === actor.endpoint.sid && event.from.party === actor.endpoint.party;
          (sourceHere ? localEffects : localIngress).set(beadID, { event, x, y, beadID });
        }
      }
    }
  }
  return { sends, receives, localEffects, localIngress };
}

function attachRowCoordinates(actors, rowByEndpoint) {
  for (const actor of actors) {
    actor._rowY = rowByEndpoint.get(endpointKey(actor.endpoint))?.y;
  }
}

function drawNatureLocalEdge(layer, effectsLayer, occurrence, towardTimeline) {
  const natureY = occurrence.y - 32;
  const fromY = towardTimeline ? natureY : occurrence.y;
  const toY = towardTimeline ? occurrence.y : natureY;
  const path = svg("path", {
    class: "local-edge nature-edge",
    d: `M ${occurrence.x} ${fromY} L ${occurrence.x} ${toY}`,
    "marker-end": "url(#arrow-local)",
  });
  const direction = towardTimeline ? "from nature" : "to nature";
  path.append(svg("title", {}, `${occurrence.event.kind} ${occurrence.event.mid} ${direction}\n${bodyPresentation(occurrence.event, viewState.verbose).json}`));
  layer.append(path);
  if (!towardTimeline) effectsLayer.append(svg("circle", { class: "local-origin", cx: occurrence.x, cy: occurrence.y, r: 3 }));

  const body = bodyLabel(occurrence.event);
  const width = arrowLabelWidth(occurrence.event.mid, body);
  drawArrowLabel(
    effectsLayer,
    occurrence.x + width / 2 + 7,
    (fromY + toY) / 2,
    occurrence.event.mid,
    occurrence.event,
    "local nature",
  );
  drawDragHandle(
    effectsLayer,
    occurrence.x,
    occurrence.y,
    occurrence.beadID,
    `${occurrence.event.mid} local ${towardTimeline ? "destination" : "source"}`,
  );
}

function drawFoldedLocalLabel(layer, occurrence) {
  const { event, x, y, beadID } = occurrence;
  const presentation = bodyPresentation(event, viewState.verbose);
  const text = [event.mid, presentation.text].filter(Boolean).join(" ");
  const description = `${event.kind} ${event.mid}: ${presentation.json}`;
  const label = svg("g", {
    class: "folded-local-label",
    "aria-label": description,
    role: "img",
    tabindex: 0,
  });
  label.append(svg("title", {}, description));
  label.append(svg("line", { x1: x, y1: y - 7, x2: x, y2: y - 31 }));
  if (presentation.midOnly) {
    const width = Math.max(30, text.length * 5.5 + 12);
    label.append(svg("rect", { x: x - width / 2, y: y - 49, width, height: 20, rx: 5 }));
  }
  label.append(svg("text", { x, y: y - 36, "text-anchor": "middle" }, text));
  bindBeadDrag(label, x, beadID);
  layer.append(label);
}

function drawLocalEdges(edgeLayer, labelLayer, occurrences, labelledBeads = new Set()) {
  for (const [key, source] of occurrences.localEffects) {
    const [layer, effectsLayer] = communicationLayers(source.event.from.party, source.event.to.party, edgeLayer, labelLayer);
    const target = occurrences.localIngress.get(key);
    if (!target) {
      drawNatureLocalEdge(layer, effectsLayer, source, false);
      continue;
    }

    if (source.y === target.y) {
      if (source.beadID === target.beadID && ["input", "output"].includes(source.event.kind)) {
        // Folding keeps one shared IO bead. A short leader replaces the
        // zero-length arrow, unless an emulator arrow already labels it.
        if (!labelledBeads.has(source.beadID)) drawFoldedLocalLabel(effectsLayer, source);
        drawDragHandle(effectsLayer, source.x, source.y, source.beadID,
          `${source.event.kind} ${source.event.mid}: ${bodyPresentation(source.event, viewState.verbose).json}`);
        continue;
      }
      const loopEndX = target.x;
      const controlY = source.y - 28;
      const selfMessage = source.event.kind === "send";
      const presentation = selfMessage ? messagePresentation(source.event.mid) : null;
      const path = svg("path", {
        class: selfMessage ? "local-edge self-message delivered" : "local-edge",
        d: `M ${source.x} ${source.y} C ${source.x} ${controlY}, ${loopEndX} ${controlY}, ${loopEndX} ${source.y}`,
        "marker-end": presentation?.marker ?? (selfMessage ? "url(#arrow-muted)" : "url(#arrow-local)"),
        ...(presentation ? { style: `stroke: ${presentation.colour}` } : {}),
      });
      path.append(svg("title", {}, `${source.event.kind} ${source.event.mid}\n${bodyPresentation(source.event, viewState.verbose).json}`));
      layer.append(path);
      drawArrowLabel(
        effectsLayer,
        (source.x + loopEndX) / 2,
        controlY - 9,
        source.event.mid,
        source.event,
        "local",
        { hideMID: presentation !== null },
      );
      drawDragHandle(effectsLayer, source.x, source.y, source.beadID, `${source.event.mid} self-send`);
      if (viewState.verbose) drawDragHandle(effectsLayer, target.x, target.y, target.beadID, `${source.event.mid} self-receive`);
      continue;
    }

    const path = svg("path", {
      class: "local-edge",
      d: `M ${source.x} ${source.y} L ${source.x} ${target.y}`,
      "marker-end": "url(#arrow-local)",
    });
    path.append(svg("title", {}, `${source.event.kind} ${source.event.mid}\n${bodyPresentation(source.event, viewState.verbose).json}`));
    layer.append(path);
    effectsLayer.append(svg("circle", { class: "local-origin", cx: source.x, cy: source.y, r: 3 }));
    const localBody = bodyLabel(source.event);
    const localWidth = arrowLabelWidth(source.event.mid, localBody);
    drawArrowLabel(
      effectsLayer,
      source.x + localWidth / 2 + 7,
      (source.y + target.y) / 2,
      source.event.mid,
      source.event,
      "local",
    );
    drawDragHandle(effectsLayer, source.x, source.y, source.beadID, `${source.event.mid} local source`);
    drawDragHandle(effectsLayer, target.x, target.y, target.beadID, `${source.event.mid} local destination`);
  }

  for (const [key, target] of occurrences.localIngress) {
    if (occurrences.localEffects.has(key)) continue;
    const [layer, effectsLayer] = communicationLayers(target.event.from.party, target.event.to.party, edgeLayer, labelLayer);
    drawNatureLocalEdge(layer, effectsLayer, target, true);
  }
}

function transferMiddle(key, source, target, rows) {
  const offset = layoutState.labelOffsets.get(key);
  if (!offset) return null;
  if (!Number.isFinite(offset.y)) {
    offset.y = receiverGapY(source, target, rows) - source.y;
    saveRunLayout();
  }
  return { x: layoutState.positions.get(`middle:${key}`), y: source.y + offset.y };
}

// Both a delivered transfer and a currently offered delivery use the same
// geometry. Later emulator decisions use this without pretending to be Sends.
function drawTransfer(layer, effectsLayer, key, source, target, event, rows, {
  delivered = false, onClick = null, description = "", presentation = null, emulator = null,
} = {}) {
  const middle = transferMiddle(key, source, target, rows);
  if (!middle) return;
  const paths = arrowSegments(source, middle, target);
  const colour = presentation ? { style: `stroke: ${presentation.colour}` } : {};
  const emulatorClass = emulator ? `emulator-edge ${delivered ? "delivered" : emulator.owedTo?.length ? "required" : "offer"}` : null;
  const first = svg("path", {
    class: emulatorClass ?? (delivered ? "message-edge delivered" : "open-send deliverable"),
    d: paths.first, ...colour,
  });
  const last = svg("path", {
    class: emulatorClass ?? (delivered ? "message-edge delivered" : "delivery-possibility"),
    d: paths.last,
    "marker-end": emulator ? presentation ? `url(#arrow-emulator-${midColourIndex(event.mid)})` : "url(#arrow-emulator)"
      : presentation?.marker ?? (delivered ? "url(#arrow-muted)" : "url(#arrow-message)"),
    ...colour,
  });
  first.append(svg("title", {}, description));
  last.append(svg("title", {}, description));
  layer.append(first, last);
  drawArrowLabel(effectsLayer, middle.x, middle.y, emulator ? decisionLabel(emulator) : event.mid, event,
    `${delivered ? "delivered" : "deliverable"}${emulator ? " emulator-label" : ""}`, {
      accessibleLabel: description, dragKey: key, onClick,
      hideMID: !emulator && presentation !== null,
    });
}

function drawMessages(edgeLayer, labelLayer, occurrences, listenPositions, current, causal, rows) {
  const outgoing = new Map(current.outgoing.map((raw, index) => {
    const event = { ...raw, pretty: current.outgoingPretty?.[index] };
    return [messageKey({ sid: event.from.sid, from: event.from.party, to: event.to.party, mid: event.mid }), event];
  }));
  const deliverable = new Set(current.deliverable.map(messageKey));
  const unacknowledged = new Set(current.unacknowledged.map(messageKey));

  for (const [key, source] of occurrences.sends) {
    if (source.event.from.party === source.event.to.party) continue;
    const awaitingACK = unacknowledged.has(key);
    const sendLabel = `${source.event.mid} send endpoint; ${awaitingACK ? "awaiting ACK" : "acknowledged"}`;
    const sendClass = `send-bead ${awaitingACK ? "unacked" : "acked"}`;
    const presentation = messagePresentation(source.event.mid);
    const received = occurrences.receives.get(key);
    const pending = outgoing.get(key);
    if (!received && !pending) continue;
    const ready = deliverable.has(key);
    const event = { ...(pending ?? source.event), pretty: source.event.pretty ?? pending?.pretty };
    const [layer, effectsLayer] = communicationLayers(event.from.party, event.to.party, edgeLayer, labelLayer);
    const description = `${event.mid} from ${event.from.party} to ${event.to.party}: ${bodyPresentation(event, viewState.verbose).json}${received ? "" : ready ? "; deliverable" : "; waiting for persistence or a listen"}`;
    const action = () => perform("/api/deliver", { message: {
      sid: event.from.sid, from: event.from.party, to: event.to.party, mid: event.mid,
    }});
    const listen = listenPositions.get(key);
    const target = received ?? (ready && listen?.status === "open" ? listen : null);
    if (target && causal.middles.has(`middle:${key}`)) {
      drawTransfer(layer, effectsLayer, key,
        { ...source, party: event.from.party }, { ...target, party: event.to.party }, event, rows,
        { delivered: Boolean(received), onClick: !received && ready && !lecturePlaying() ? action : null, description, presentation });
      if (received) drawDragHandle(effectsLayer, received.x, received.y, received.beadID,
        `${event.mid} receive endpoint`, "receive-bead");
      else if (!viewState.verbose) drawDragHandle(effectsLayer, target.x, target.y, target.beadID,
        `${event.mid} pending receive endpoint`, "pending-receive-bead");
    } else {
      // A Send that is not yet deliverable stays beside its source. Durable
      // outgoing obligations also remain visible while that sender replays.
      const endX = source.x + 34;
      const endY = source.y - 24 - source.slot * 20;
      const path = svg("path", {
        class: "open-send pending",
        d: `M ${source.x} ${source.y} C ${source.x + 9} ${source.y}, ${source.x + 12} ${endY}, ${endX} ${endY}`,
        "marker-end": presentation?.marker ?? "url(#arrow-muted)",
        ...(presentation ? { style: `stroke: ${presentation.colour}` } : {}),
      });
      path.append(svg("title", {}, description));
      layer.append(path);
      const visible = bodyPresentation(event, viewState.verbose);
      const width = arrowLabelWidth(presentation && !visible.midOnly ? "" : event.mid, visible.text);
      drawArrowLabel(effectsLayer, endX + width / 2 + 7, endY, event.mid, event, "pending",
        { accessibleLabel: description, hideMID: presentation !== null });
    }
    effectsLayer.append(svg("circle", {
      class: `message-origin ${ready ? "ready" : ""}`, cx: source.x, cy: source.y, r: 3,
      ...(presentation ? { style: `stroke: ${presentation.colour}` } : {}),
    }));
    drawDragHandle(effectsLayer, source.x, source.y, source.beadID, sendLabel, sendClass);
  }
}

function drawEmulatorTransfers(edgeLayer, labelLayer, controlLayer, current, causal, rows, rowByEndpoint) {
  const drawnChoices = new Set();
  const projection = [...rowByEndpoint].map(([endpoint, row]) => `${endpoint}:${row?.y}`).join(";");
  if (projection !== emulatorProjection) {
    // Automatic placements follow the vertical projection in both directions.
    // Deliberately dragged labels retain their offset relative to the sender.
    resetAutomaticLabelY(layoutState.labelOffsets);
    emulatorProjection = projection;
  }
  const occupied = current.visualTransfers.flatMap(transfer => {
    const offset = layoutState.labelOffsets.get(transfer.key);
    const row = emulatorRow(transfer.decision.from, rowByEndpoint);
    return row && Number.isFinite(offset?.y)
      ? [{ x: layoutState.positions.get(`middle:${transfer.key}`), y: row.y + offset.y }] : [];
  });
  let placed = false;
  for (const transfer of current.visualTransfers) {
    const { decision } = transfer;
    const info = causal.middles.get(`middle:${transfer.key}`);
    const sourceRow = emulatorRow(decision.from, rowByEndpoint);
    const targetRow = emulatorRow(decision.to, rowByEndpoint);
    if (!info || !sourceRow || !targetRow) continue;
    if (!transfer.selected) drawnChoices.add(transfer.key);
    const [layer, effectsLayer, actionsLayer] = communicationLayers(decision.from.party, decision.to.party, edgeLayer, labelLayer, controlLayer);
    const source = {
      x: layoutState.positions.get(info.sourceID), y: sourceRow.y, party: decision.from.party,
    };
    const target = {
      x: layoutState.positions.get(info.targetID), y: targetRow.y, party: decision.to.party,
    };
    const offset = layoutState.labelOffsets.get(transfer.key);
    if (offset && !Number.isFinite(offset.y)) {
      const x = layoutState.positions.get(info.id);
      const y = freeEmulatorLabelY(x, receiverGapY(source, target, rows), occupied);
      offset.y = y - source.y;
      offset.autoY = true;
      occupied.push({ x, y });
      placed = true;
    }
    const event = { mid: decision.mid, body: decision.body, pretty: decision.pretty };
    const state = transfer.admitted ? "output delivered" : transfer.selected ? "selected; output pending"
      : decision.owedTo?.length ? "required delivery" : "optional output offer";
    const description = `${decisionLabel(decision)} from ${decision.from.party} to ${decision.to.party}: ${JSON.stringify(decision.body)}; ${state}`;
    drawTransfer(layer, effectsLayer, transfer.key, source, target, event, rows, {
      delivered: transfer.admitted,
      onClick: transfer.selected || executionStopped() ? null : () => chooseEmulatorDecision(decision),
      description, presentation: messagePresentation(decision.mid), emulator: decision,
    });
    drawDragHandle(effectsLayer, source.x, source.y, info.sourceID,
      `${decisionLabel(decision)} ${decision.inputIndex < 0 ? "virtual source" : "input"}`);
    if (transfer.admitted) drawDragHandle(effectsLayer, target.x, target.y, info.targetID,
      `${decisionLabel(decision)} output available to parent`, "receive-bead");
    if (!transfer.admitted) {
      const point = svg("g", { class: "pending-delivery",
        role: "button", tabindex: 0,
        "aria-disabled": transfer.selected || executionStopped() ? "true" : "false",
        "aria-label": `${decisionLabel(decision)} at ${decision.to.party}: ${state}; drag horizontally` });
      point.append(svg("title", {}, `${decision.to.party}: ${state}; drag horizontally${!transfer.selected && !executionStopped() ? ", click to deliver" : ""}`));
      point.append(svg("circle", { class: "bead-hit-area", cx: target.x, cy: target.y, r: 15 }));
      point.append(svg("rect", { class: `emulator-destination ${decision.owedTo?.length ? "required" : "offer"}`,
        x: target.x - 5, y: target.y - 5, width: 10, height: 10, rx: 2 }));
      if (!transfer.selected && !executionStopped()) {
        point.addEventListener("click", () => {
          if (suppressedClickBead === info.targetID) return;
          chooseEmulatorDecision(decision);
        });
        point.addEventListener("keydown", event => {
          if (event.key !== "Enter" && event.key !== " ") return;
          event.preventDefault();
          chooseEmulatorDecision(decision);
        });
      }
      bindBeadDrag(point, target.x, info.targetID);
      // In the folded view a parent's horizon can occupy this same point.
      // Keep the visible delivery control on top so dragging grabs its bead.
      actionsLayer.append(point);
    }
  }
  if (placed) saveRunLayout();
  return drawnChoices;
}

function drawOtherEmulatorChoices(choices) {
  emulatorChoices.hidden = choices.length === 0;
  emulatorChoiceButtons.replaceChildren(...choices.map(choice => {
    const button = document.createElement("button");
    button.type = "button";
    const route = hasDeliveryArrow(choice) ? ` · ${choice.from.party} → ${choice.to.party}` : "";
    button.textContent = `${decisionLabel(choice)}${route} · ${choice.owedTo?.length ? "required" : "optional"}`;
    button.disabled = executionStopped();
    button.addEventListener("click", () => chooseEmulatorDecision(choice));
    return button;
  }));
}

function locateListens(rowByEndpoint, causal) {
  const positions = new Map();
  for (const [key, info] of causal.listens) {
    const row = rowByEndpoint.get(info.endpointID);
    if (!row) continue;
    positions.set(key, {
      ...info,
      x: layoutState.positions.get(info.beadID),
      y: row.y,
    });
  }
  return positions;
}

function drawListens(controlLayer, positions, current) {
  const deliverable = new Set(current.deliverable.map(messageKey));
  for (const { listen, status, beadID, x, y } of positions.values()) {
    const [layer] = communicationLayers(listen.from, listen.to, controlLayer);
    const ready = status === "open" && deliverable.has(messageKey(listen));
    const name = `${listen.from}:${listen.mid}`;
    const stateLabel = status === "open" ? "Open" : status === "consumed" ? "Consumed" : "Closed";
    const port = svg("g", {
      class: `listen-port ${status} ${ready ? "ready" : ""}`,
      role: "img",
      "aria-label": `${stateLabel} listen ${name}`,
    });
    port.append(svg("title", {}, `${stateLabel} listen ${name}`));
    port.append(svg("line", { x1: x, y1: y, x2: x, y2: y - 21 }));
    port.append(svg("circle", { cx: x, cy: y - 24, r: 4 }));
    if (status === "closed") {
      port.append(svg("path", { class: "listen-closed-mark", d: `M ${x - 3} ${y - 27} L ${x + 3} ${y - 21} M ${x + 3} ${y - 27} L ${x - 3} ${y - 21}` }));
    }
    port.append(svg("text", { x, y: y - 33, "text-anchor": "middle" }, name));
    layer.append(port);
    if (status !== "consumed") drawDragHandle(layer, x, y, beadID, `${stateLabel.toLowerCase()} listen ${name}`);
  }
}

function toggleAutoplay(actorID) {
  if (runConnection.expired || executionStopped() || viewState.autoStep || lecturePlaying()) return;
  const party = snapshot.actors.find(actor => endpointKey(actor.endpoint) === actorID)?.endpoint.party;
  suspendedAutoplayParties.delete(party);
  if (layoutState.autoplay.has(actorID)) layoutState.autoplay.delete(actorID);
  else layoutState.autoplay.add(actorID);
  notice.textContent = "";
  resetAutoplayBurst();
  saveRunLayout();
  render(snapshot);
  scheduleAutoplay();
}

function nextAutoplayAction() {
  if (runConnection.expired || !snapshot || executionStopped() || lecturePlaying()) return null;
  const enabled = snapshot.actors
    .filter(actor => actorControlState(actor).mayAutoplay && shouldAutoplay(actor))
    .sort((left, right) => left.endpoint.party.localeCompare(right.endpoint.party) || left.endpoint.sid.localeCompare(right.endpoint.sid));
  if (enabled.length === 0) return null;

  const lastIndex = enabled.findIndex(actor => endpointKey(actor.endpoint) === lastAutoplayEndpoint);
  for (let offset = 1; offset <= enabled.length; offset++) {
    const candidate = enabled[(lastIndex + offset) % enabled.length];
    if (candidate.emulated) {
      if (!oldestDecisionFor(snapshot, candidate.endpoint)) continue;
      const decision = oldestEnabledDecision(snapshot, enabled
        .filter(actor => actor.emulated)
        .map(actor => actor.endpoint));
      const actor = enabled.find(actor => endpointKey(actor.endpoint) === endpointKey(decision.to));
      return { actor, path: "/api/decision", payload: decisionPayload(decision) };
    } else if (actorControlState(candidate).mayStep) {
      return { actor: candidate, path: "/api/step", payload: { endpoint: candidate.endpoint } };
    }
  }
  return null;
}

function scheduleAutoplay() {
  if (autoplayRunning || autoplayPaused || activeDrag || instructionDialog.open || decisionDialog.open || busy || !nextAutoplayAction()) return;
  void runAutoplay();
}

function waitForAutoplayInterval() {
  return new Promise(resolve => window.setTimeout(resolve, AUTOPLAY_INTERVAL_MS));
}

async function runAutoplay() {
  if (autoplayRunning) return;
  autoplayRunning = true;
  try {
    while (!autoplayPaused && !activeDrag && !instructionDialog.open && !decisionDialog.open) {
      const action = nextAutoplayAction();
      if (!action) break;
      if (!viewState.autoStep && autoplayRemaining === 0) {
        autoplayPaused = true;
        render(snapshot);
        notice.textContent = `Autoplay paused after ${AUTOPLAY_LIMIT} actions. Make a manual action or toggle autoplay to resume.`;
        break;
      }

      const generation = autoplayGeneration;
      await waitForAutoplayInterval();
      if (generation !== autoplayGeneration || activeDrag || instructionDialog.open || decisionDialog.open) continue;

      lastAutoplayEndpoint = endpointKey(action.actor.endpoint);
      const advanced = await perform(action.path, action.payload, { automatic: true });
      if (!advanced) break;
      if (!viewState.autoStep) autoplayRemaining--;
    }
  } finally {
    autoplayRunning = false;
    if (!autoplayPaused && !activeDrag && !busy && nextAutoplayAction()) scheduleAutoplay();
  }
}

async function perform(path, payload = {}, { automatic = false } = {}) {
  if (runConnection.expired || busy || !snapshot || (executionStopped() && path !== "/api/reset")) return;
  if (lecturePlaying() && path !== "/api/reset") return false;
  if (!automatic) resetAutoplayBurst();
  if (path === "/api/crash" && !viewState.autoStep) {
    suspendedAutoplayParties.add(payload.party);
    for (const actor of snapshot.actors) {
      if (actor.endpoint.party === payload.party) layoutState.autoplay.delete(endpointKey(actor.endpoint));
    }
    saveRunLayout();
  }
  busy = true;
  resetButton.disabled = true;
  notice.textContent = "";
  let succeeded = false;
  let updated = false;
  try {
    const response = await runConnection.request(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ revision: snapshot.revision, ...payload }),
    });
    if (runConnection.expired) return false;
    const data = await response.json();
    if (runConnection.expired) return false;
    if (data.snapshot) {
      render(data.snapshot);
      notice.textContent = data.error || "";
    } else {
      render(data);
    }
    updated = true;
    succeeded = response.ok;
    if (succeeded && path === "/api/crash") document.querySelector(".timeline-scroll").scrollLeft = 0;
  } catch (error) {
    if (!runConnection.expired) {
      connection.textContent = "Disconnected";
      connection.className = "connection error";
      notice.textContent = error.message;
    }
  } finally {
    busy = false;
    resetButton.disabled = runConnection.expired;
    if (updated) render(snapshot);
    if (!automatic) scheduleAutoplay();
  }
  return succeeded;
}

showBaseToggle.addEventListener("change", () => {
  viewState.showBase = showBaseToggle.checked;
  saveViewState();
  notice.textContent = "";
  resetAutoplayBurst();
  if (snapshot) render(snapshot);
  scheduleAutoplay();
});

foldEmulatorsToggle.addEventListener("change", () => {
  viewState.foldEmulators = foldEmulatorsToggle.checked;
  saveViewState();
  if (snapshot) render(snapshot);
});

verboseToggle.addEventListener("change", () => {
  viewState.verbose = verboseToggle.checked;
  saveViewState();
  notice.textContent = "";
  if (snapshot) render(snapshot);
});

autoStepToggle.addEventListener("change", () => {
  viewState.autoStep = autoStepToggle.checked;
  saveViewState();
  notice.textContent = "";
  resetAutoplayBurst();
  if (snapshot) render(snapshot);
  scheduleAutoplay();
});

partySpacing.addEventListener("input", () => {
  viewState.partyGap = Number(partySpacing.value);
  partySpacingValue.value = partySpacing.value;
  saveViewState();
  if (snapshot) render(snapshot);
});

recoveryToggle.addEventListener("change", () => {
  void perform("/api/recovery", { manual: recoveryToggle.checked });
});

globalTimeToggle.addEventListener("change", () => {
  viewState.globalTime = globalTimeToggle.checked;
  saveViewState();
  if (snapshot) render(snapshot);
});

instructionTo.addEventListener("change", updateInstructionMIDs);
instructionCancel.addEventListener("click", closeInstructionDialog);
instructionSilent.addEventListener("click", () => {
  const endpoint = controlledActor?.endpoint;
  const action = endpoint ? perform("/api/step", { endpoint }) : null;
  closeInstructionDialog();
  if (action) void action;
});
instructionForm.addEventListener("submit", event => {
  event.preventDefault();
  const endpoint = controlledActor?.endpoint;
  if (!endpoint || instructionSend.disabled) return;
  const instruction = {
    to: instructionTo.value,
    mid: instructionMID.value,
    body: instructionBody.value,
  };
  const action = perform("/api/instruct", { endpoint, instruction });
  closeInstructionDialog();
  void action;
});
instructionDialog.addEventListener("close", () => {
  controlledActor = null;
  if (!busy) scheduleAutoplay();
});

decisionCancel.addEventListener("click", closeDecisionDialog);
decisionDialog.addEventListener("close", () => {
  editedDecision = null;
  if (!busy) scheduleAutoplay();
});
function updateDecisionHelp() {
  if (decisionFormat.value === "json") {
    try { JSON.parse(decisionBody.value); }
    catch {
      decisionHelp.textContent = "Invalid JSON will be interpreted as null. You can still deliver this output.";
      return;
    }
  }
  decisionHelp.textContent = "Choose any JSON value, or cancel to leave this choice open.";
}
decisionBody.addEventListener("input", updateDecisionHelp);
decisionFormat.addEventListener("change", () => {
  if (decisionFormat.value === "json") decisionBody.value = JSON.stringify(decisionBody.value);
  else {
    try {
      const value = JSON.parse(decisionBody.value);
      decisionBody.value = typeof value === "string" ? value : JSON.stringify(value);
    } catch { /* Keep the text when choosing the string interpretation. */ }
  }
  updateDecisionHelp();
});
for (const button of document.querySelectorAll("[data-decision-bit]")) {
  button.addEventListener("click", () => {
    decisionFormat.value = "json";
    decisionBody.value = button.dataset.decisionBit;
    decisionHelp.textContent = "This is a numeric bit, not a quoted string.";
  });
}
decisionForm.addEventListener("submit", event => {
  event.preventDefault();
  if (!editedDecision) return;
  const { decision, revision } = editedDecision;
  if (!decisionStillOpen(snapshot, decision)) {
    closeDecisionDialog();
    notice.textContent = "That emulator offer is no longer open.";
    return;
  }
  const body = parseDecisionValue(decisionBody.value, decisionFormat.value);
  const action = perform("/api/decision", { ...decisionPayload(decision, body), revision });
  closeDecisionDialog();
  void action;
});

resetButton.addEventListener("click", () => {
  if (snapshot?.challenge) {
    location.assign(snapshot.challenge.startURL);
    return;
  }
  const action = perform("/api/reset");
  closeInstructionDialog();
  closeDecisionDialog();
  void action;
});

window.addEventListener("pagehide", () => runConnection.stopHeartbeat());
window.addEventListener("pageshow", () => {
  if (snapshot) runConnection.startHeartbeat({ immediate: true });
});
document.addEventListener("visibilitychange", () => {
  if (!document.hidden && snapshot) runConnection.startHeartbeat({ immediate: true });
});

try {
  const response = await runConnection.request("/api/snapshot", { cache: "no-store" });
  if (!runConnection.expired) {
    if (!response.ok) throw new Error(`Snapshot failed: ${response.status}`);
    render(await response.json());
    runConnection.startHeartbeat();
    scheduleAutoplay();
  }
} catch (error) {
  if (!runConnection.expired) {
    connection.textContent = "Disconnected";
    connection.className = "connection error";
    notice.textContent = error.message;
  }
}
