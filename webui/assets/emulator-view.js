const endpointKey = endpoint => `${endpoint.sid}|${endpoint.party}`;
const occurrence = (endpoint, index) => `${endpointKey(endpoint)}#${index}`;

export function decisionKey(decision) {
  return `decision:${decision.sid}|${decision.order}|${decision.id}`;
}

export function hasDeliveryArrow(decision) {
  return decision.kind === "deliverFromTo" && Boolean(decision.from?.party && decision.from.sid &&
    decision.to?.party && decision.to.sid);
}

// The diagram may illustrate a choice with an arrow. Actual outputs always
// occupy their own history beads, including outputs the arrow does not depict.
export function emulatorTransfers(current) {
  const transfers = [];
  const outputCounts = new Map();
  for (const delivery of current.emulatorDeliveries ?? []) {
    const { decision, endpoint } = delivery;
    if (!hasDeliveryArrow(decision) || endpointKey(endpoint) !== endpointKey(decision.to)) continue;
    const key = decisionKey(decision);
    const count = outputCounts.get(key) ?? 0;
    outputCounts.set(key, count + 1);
    transfers.push({ ...delivery, key: count === 0 ? key : `${key}:output:${count}`, selected: true });
  }
  for (const decision of current.emulatorDecisions ?? []) {
    if (hasDeliveryArrow(decision)) {
      transfers.push({ decision, key: decisionKey(decision), selected: false, admitted: false });
    }
  }
  return transfers.map(transfer => ({
    ...transfer,
    ...(transfer.decision.inputIndex < 0
      ? {
          sourceID: `emulator-source:${endpointKey(transfer.decision.from)}`,
          sourceAnchor: transfer.decision.from,
        }
      : { sourceOccurrence: occurrence(transfer.decision.from, transfer.decision.inputIndex) }),
    ...(transfer.admitted
      ? { targetOccurrence: occurrence(transfer.endpoint, transfer.outputIndex) }
      : {
          targetID: `emulator-target:${transfer.key}`,
          targetAnchor: transfer.decision.to,
        }),
    delivered: transfer.admitted,
  }));
}

export function oldestDecisionFor(current, endpoint) {
  const key = endpointKey(endpoint);
  return (current.emulatorDecisions ?? []).find(decision => hasDeliveryArrow(decision) && endpointKey(decision.to) === key) ?? null;
}

export function oldestEnabledDecision(current, endpoints) {
  const enabled = new Set(endpoints.map(endpointKey));
  return (current.emulatorDecisions ?? []).find(decision => hasDeliveryArrow(decision) && enabled.has(endpointKey(decision.to))) ?? null;
}

export function decisionPayload(decision, ...value) {
  return { sid: decision.sid, decision: decision.id, order: decision.order,
    ...(value.length ? { body: value[0] } : {}) };
}

export function decisionLabel(decision) {
  const child = decision.sid.split("/").filter(Boolean).at(-1);
  const name = hasDeliveryArrow(decision) && decision.mid ? decision.mid : decision.id;
  return `${decision.protocol || "Emulator"} · ${child}/${name}`;
}

export function parseDecisionValue(text, mode) {
  if (mode === "string") return text;
  try { return JSON.parse(text); }
  catch { return null; }
}

export function decisionStillOpen(current, decision) {
  return (current.emulatorDecisions ?? []).some(candidate =>
    decisionKey(candidate) === decisionKey(decision));
}

// Folding is only a vertical projection. Keep every endpoint's history and
// causal beads in the full model; map passive rows onto their visible parent.
// If Nature is hidden and no parent row remains, keep the emulator row visible.
export function projectEmulatorActors(actors, { foldEmulators = false, showBase = true } = {}) {
  const candidates = actors.filter(actor => showBase || actor.endpoint.sid !== "/base");
  const byEndpoint = new Map(candidates.map(actor => [endpointKey(actor.endpoint), actor]));
  const rowEndpoints = new Map();
  for (const actor of candidates) {
    let target = actor;
    if (foldEmulators && actor.emulated) {
      let sid = actor.endpoint.sid;
      while ((sid = sid.slice(0, sid.lastIndexOf("/")))) {
        const parent = byEndpoint.get(endpointKey({ ...actor.endpoint, sid }));
        if (!parent) continue;
        target = parent;
        if (!parent.emulated) break;
      }
    }
    rowEndpoints.set(endpointKey(actor.endpoint), endpointKey(target.endpoint));
  }
  const visibleActors = candidates.filter(actor =>
    rowEndpoints.get(endpointKey(actor.endpoint)) === endpointKey(actor.endpoint));
  return { visibleActors, projectedActors: candidates, rowEndpoints };
}

export function emulatorRow(endpoint, rowByEndpoint) {
  let sid = endpoint.sid;
  while (sid) {
    const row = rowByEndpoint.get(endpointKey({ ...endpoint, sid }));
    if (row) return row;
    sid = sid.slice(0, sid.lastIndexOf("/"));
  }
  return null;
}

// Keep newly offered labels individually reachable when several broadcasts
// meet the same party gap. User-positioned points are never rearranged.
export function freeEmulatorLabelY(x, y, occupied) {
  for (let attempt = 0; ; attempt++) {
    const offset = attempt === 0 ? 0 : Math.ceil(attempt / 2) * 40 * (attempt % 2 ? -1 : 1);
    const candidate = y + offset;
    if (!occupied.some(point => Math.abs(point.x - x) < 210 && Math.abs(point.y - candidate) < 38)) return candidate;
  }
}

export function resetAutomaticLabelY(offsets) {
  for (const offset of offsets.values()) {
    if (offset.autoY) offset.y = null;
  }
}
