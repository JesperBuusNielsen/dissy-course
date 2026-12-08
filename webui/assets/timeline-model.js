// Durable history survives recovery; a crash removes its volatile suffix. This module gives its visual objects
// movable beads, orders those beads on each Actor timeline, and maintains the
// minimum-distance rule between neighbouring beads. Global Time additionally
// keeps transfers forward, including placeholders for possible deliveries.
// These layout constraints impose neither wall-clock time nor delivery order.
export const layout = {
  top: 34,
  partyHeader: 28,
  row: 82,
  partyGap: 80,
  left: 54,
  origin: 182,
  column: 150,
  beadGap: 64,
  right: 150,
};

// Party spacing is independent of the spacing between actors within a party.
export function arrangeActors(actors, partyGap = layout.partyGap) {
  const parties = new Map();
  for (const actor of actors) {
    const party = actor.endpoint.party;
    if (!parties.has(party)) parties.set(party, []);
    parties.get(party).push(actor);
  }
  const rows = [];
  let y = layout.top;
  for (const party of [...parties.keys()].sort()) {
    rows.push({ type: "party", party,
      corrupted: parties.get(party).some(actor => actor.corrupted),
      y: y + layout.partyHeader / 2 });
    y += layout.partyHeader;
    for (const actor of parties.get(party).sort((a, b) => a.endpoint.sid.localeCompare(b.endpoint.sid))) {
      rows.push({ type: "actor", actor, y: y + layout.row / 2 });
      y += layout.row;
    }
    y += partyGap;
  }
  return { rows, height: Math.max(310, y + 10) };
}

export function createLayoutState({ positions = new Map(), labelOffsets = new Map(), autoplay = new Set(), compactTypes = false } = {}) {
  return { positions, labelOffsets, autoplay, compactTypes };
}

export function endpointKey(endpoint) {
  return `${endpoint.sid}|${endpoint.party}`;
}

export function messageKey(message) {
  return `${message.sid}|${message.from}|${message.to}|${message.mid}`;
}

export function transferKey(event) {
  return `${endpointKey(event.from)}>${endpointKey(event.to)}|${event.mid}`;
}

function sameEndpoint(left, right) {
  return left.sid === right.sid && left.party === right.party;
}

function messageFromEvent(event) {
  return {
    sid: event.from.sid,
    from: event.from.party,
    to: event.to.party,
    mid: event.mid,
  };
}

function eventMessageKey(event) {
  return messageKey(messageFromEvent(event));
}

function sendBeadID(event) {
  return `send:${eventMessageKey(event)}`;
}

function receiveBeadID(event) {
  return `receive:${eventMessageKey(event)}`;
}

function localBeadID(event, ordinal) {
  return `local:${event.kind}:${transferKey(event)}#${ordinal}`;
}

function headBeadID(endpoint) {
  return `head:${endpointKey(endpoint)}`;
}

function autoplayBeadID(endpoint) {
  return `autoplay:${endpointKey(endpoint)}`;
}

function horizonBeadID(endpoint) {
  return `horizon:${endpointKey(endpoint)}`;
}

// Choices belong to the activation's recorded call order even though they are
// private history records, not protocol effects or incoming messages.
function isActivationRecord(event, endpoint) {
  switch (event.kind) {
  case "choice":
  case "send":
  case "listen":
  case "type":
  case "terminate":
  case "retire":
    return true;
  case "input":
  case "output":
    return sameEndpoint(event.from, endpoint);
  default:
    return false;
  }
}

function groupHistory(actor) {
  const groups = [];
  for (let cursor = 0; cursor < actor.history.length;) {
    const item = actor.history[cursor];
    if (item.event.kind === "activate") {
      const effects = [];
      let next = cursor + 1;
      while (next < actor.history.length && isActivationRecord(actor.history[next].event, actor.endpoint)) {
        effects.push(actor.history[next]);
        next++;
      }
      groups.push({ kind: "activation", item, effects, seenAt: item.seenAt });
      cursor = next;
      continue;
    }
    groups.push({ kind: "ingress", item, effects: [], seenAt: item.seenAt });
    cursor++;
  }
  return groups;
}

export function occurrenceKey(actor, item) {
  return `${endpointKey(actor.endpoint)}#${item.index}`;
}

function addUnique(sequence, value) {
  if (sequence.at(-1) !== value && !sequence.includes(value)) sequence.push(value);
}

function eventBeadID(actor, item, localOrdinals) {
  const event = item.event;
  switch (event.kind) {
  case "input":
  case "output":
    return localBeadID(event, localOrdinals.get(occurrenceKey(actor, item)) ?? 0);
  case "send":
    return sendBeadID(event);
  case "receive":
  case "listen":
    return receiveBeadID(event);
  default:
    return `event:${occurrenceKey(actor, item)}`;
  }
}

function indexLocalOccurrences(current) {
  const ordinals = new Map();
  for (const actor of current.actors) {
    const counts = new Map();
    for (const item of actor.history) {
      const event = item.event;
      if (event.kind !== "input" && event.kind !== "output") continue;
      const key = `${event.kind}:${transferKey(event)}`;
      const ordinal = counts.get(key) ?? 0;
      counts.set(key, ordinal + 1);
      ordinals.set(occurrenceKey(actor, item), ordinal);
    }
  }
  return ordinals;
}

function indexLocalCreation(current, localOrdinals) {
  const creation = new Map();
  for (const actor of current.actors) {
    for (const item of actor.history) {
      const event = item.event;
      if ((event.kind !== "input" && event.kind !== "output") ||
          !sameEndpoint(event.from, actor.endpoint)) continue;
      creation.set(eventBeadID(actor, item, localOrdinals), {
        endpointID: endpointKey(actor.endpoint),
        index: item.index,
        seenAt: item.seenAt,
      });
    }
  }
  return creation;
}

// A local egress batch is atomic. Its serialized order in the receiver's
// history is an implementation detail between distinct streams, not a causal
// order observed by the receiving StateMachine. Display such an ingress batch
// in its producer's call order so its shared beads have one compatible order
// on both timelines. Repeated values on one stream are paired by ordinal.
function orderLocalIngressBatches(actor, groups, localOrdinals, localCreation) {
  const ordered = [];
  for (let cursor = 0; cursor < groups.length;) {
    const group = groups[cursor];
    if (group.kind !== "ingress") {
      ordered.push(group);
      cursor++;
      continue;
    }

    let next = cursor + 1;
    while (next < groups.length && groups[next].kind === "ingress" && groups[next].seenAt === group.seenAt) next++;
    const batch = groups.slice(cursor, next);
    const creation = batch.map(entry => localCreation.get(eventBeadID(actor, entry.item, localOrdinals)));
    const first = creation[0];
    if (first && creation.every(entry => entry &&
      entry.endpointID === first.endpointID && entry.seenAt === first.seenAt)) {
      batch.sort((left, right) => {
        const leftCreation = localCreation.get(eventBeadID(actor, left.item, localOrdinals));
        const rightCreation = localCreation.get(eventBeadID(actor, right.item, localOrdinals));
        return leftCreation.index - rightCreation.index;
      });
    }
    ordered.push(...batch);
    cursor = next;
  }
  return ordered;
}

function buildBeadModel(current, timeMode, state = createLayoutState(), compactTypes = false) {
  const localOrdinals = indexLocalOccurrences(current);
  const localCreation = indexLocalCreation(current, localOrdinals);
  const histories = new Map(current.actors.map(actor => [
    endpointKey(actor.endpoint),
    orderLocalIngressBatches(actor, groupHistory(actor), localOrdinals, localCreation),
  ]));
  const beads = new Map();
  const beadByOccurrence = new Map();
  const actors = new Map();
  const listens = new Map();
  const received = new Set();

  function ensureBead(id, attributes = {}) {
    if (!beads.has(id)) beads.set(id, { id });
    const bead = beads.get(id);
    for (const [key, value] of Object.entries(attributes)) {
      if (value !== undefined && bead[key] === undefined) bead[key] = value;
    }
    return bead;
  }

  function bindOccurrence(actor, item, role) {
    const event = item.event;
    const id = eventBeadID(actor, item, localOrdinals);
    const endpointID = endpointKey(actor.endpoint);
    const attributes = {
      kind: event.kind,
      label: event.kind === "choice" ? event.cid : event.mid || event.protocol || event.kind,
    };
    if (role === "effect" && event.kind !== "listen") attributes.creationEndpoint = endpointID;
    ensureBead(id, attributes);
    beadByOccurrence.set(occurrenceKey(actor, item), id);
    if (event.kind === "receive") received.add(eventMessageKey(event));
    return id;
  }

  for (const actor of current.actors) {
    const endpointID = endpointKey(actor.endpoint);
    const historyGroups = histories.get(endpointID) ?? [];
    const latestActivation = historyGroups.filter(group => group.kind === "activation").at(-1) ?? null;
    const beforeHead = [];
    const afterHead = [];
    const listenOrder = [];
    let afterLatestActivation = latestActivation === null;

    for (const historyGroup of historyGroups) {
      if (historyGroup.kind === "activation") {
        for (const item of historyGroup.effects) {
          const event = item.event;
          if (event.kind === "terminate") continue;
          if (event.kind === "listen") {
            const id = bindOccurrence(actor, item, "listen");
            const message = messageFromEvent(event);
            const key = messageKey(message);
            ensureBead(id, {
              kind: "listen",
              label: `${message.from}:${message.mid}`,
              creationEndpoint: endpointID,
            });
            listens.set(key, { beadID: id, endpointID, listen: message, item });
            listenOrder.push(key);
            continue;
          }
          addUnique(beforeHead, bindOccurrence(actor, item, "effect"));
        }
        if (historyGroup === latestActivation) afterLatestActivation = true;
        continue;
      }

      const id = bindOccurrence(actor, historyGroup.item, "ingress");
      addUnique(afterLatestActivation ? afterHead : beforeHead, id);
    }

    const autoplayID = autoplayBeadID(actor.endpoint);
    const headID = headBeadID(actor.endpoint);
    const horizonID = horizonBeadID(actor.endpoint);
    const persistID = `persist:${endpointID}`;
    ensureBead(autoplayID, { kind: "autoplay", label: `${actor.endpoint.party} ${actor.endpoint.sid} autoplay` });
    if (!actor.emulated) ensureBead(headID, { kind: "head", label: `${actor.endpoint.party} ${actor.endpoint.sid} HEAD` });
    ensureBead(horizonID, { kind: "horizon", label: `${actor.endpoint.party} ${actor.endpoint.sid} horizon` });
    actors.set(endpointID, {
      actor,
      beforeHead,
      afterHead,
      autoplayID,
      headID,
      horizonID,
      listenOrder,
      persistID,
    });
  }

  const open = new Set(current.openListens.map(messageKey));
  for (const [key, info] of listens) {
    info.status = received.has(key) ? "consumed" : open.has(key) ? "open" : "closed";
  }

  const orders = new Map();
  for (const [endpointID, info] of actors) {
    const order = [];
    addUnique(order, info.autoplayID);
    for (const id of info.beforeHead) addUnique(order, id);
    if (!info.actor.emulated) addUnique(order, info.headID);
    for (const id of info.afterHead) addUnique(order, id);
    addUnique(order, info.horizonID);
    for (const key of info.listenOrder) {
      const listen = listens.get(key);
      if (listen?.status !== "consumed") addUnique(order, listen.beadID);
    }
    if (current.manualPersistence) {
      // An open Listen is an anchor for a future Receive, not the position
      // where its Listen call occurred. Only historical beads bound the cut.
      const historical = new Map();
      for (const item of info.actor.history) {
        if (["activate", "listen", "terminate"].includes(item.event.kind)) continue;
        const id = beadByOccurrence.get(occurrenceKey(info.actor, item));
        if (id) historical.set(id, item.index);
      }
      const frontier = info.actor.persisted ?? 0;
      let insertion = order.indexOf(info.actor.emulated ? info.horizonID : info.headID);
      let lastDurable = -1;
      let firstVolatile = -1;
      for (let index = 0; index < order.length; index++) {
        const position = historical.get(order[index]);
        if (position === undefined) continue;
        if (position < frontier) lastDurable = index;
        else if (firstVolatile < 0) firstVolatile = index;
      }
      if (firstVolatile >= 0) insertion = firstVolatile;
      else if (lastDurable >= insertion) insertion = lastDurable + 1;
      ensureBead(info.persistID, { kind: "persist", label: "Persisted history frontier" });
      order.splice(insertion, 0, info.persistID);
    }
    orders.set(endpointID, order);
  }

  // A transfer's movable label is a virtual bead attached to its source.
  // Adapters may also provide transfers between local input/output beads.
  const transfers = new Map((current.visualTransfers ?? []).map(transfer => [transfer.key, transfer]));
  const ready = new Set(current.deliverable.map(messageKey));
  for (const actor of current.actors) for (const { event } of actor.history) {
    if (event.kind !== "send" || event.from.party === event.to.party) continue;
    const key = eventMessageKey(event);
    if (received.has(key) || ready.has(key)) transfers.set(key, {
      key, sourceID: `send:${key}`, targetID: `receive:${key}`, delivered: received.has(key),
    });
  }
  const middles = new Map();
  const followers = new Map();
  const targetSlots = new Map();
  for (const raw of transfers.values()) {
    if (raw.sourceAnchor && raw.sourceID) {
      // An adversarial offer need not have a sender input. Its source is a
      // geometric anchor only: it adds no event or local ordering relation.
      let sid = raw.sourceAnchor.sid;
      let anchor;
      while (sid && !anchor) {
        anchor = actors.get(endpointKey({ ...raw.sourceAnchor, sid }));
        sid = sid.slice(0, sid.lastIndexOf("/"));
      }
      ensureBead(raw.sourceID, { kind: "emulator-source", label: "Emulator offer source",
        anchorID: anchor?.horizonID });
    }
    if (raw.targetAnchor && raw.targetID) {
      // Each possible delivery has its own movable destination. These are
      // layout placeholders, not history events or an order between choices.
      const anchorID = actors.get(endpointKey(raw.targetAnchor))?.horizonID;
      const slot = targetSlots.get(anchorID) ?? 0;
      targetSlots.set(anchorID, slot + 1);
      ensureBead(raw.targetID, { kind: "transfer-target", label: "Possible delivery",
        anchorID, initialOffset: (slot + 1) * layout.beadGap });
    }
    const transfer = { ...raw,
      sourceID: raw.sourceID ?? beadByOccurrence.get(raw.sourceOccurrence),
      targetID: raw.targetID ?? beadByOccurrence.get(raw.targetOccurrence),
    };
    if (!beads.has(transfer.sourceID) || !beads.has(transfer.targetID)) continue;
    const id = `middle:${transfer.key}`;
    ensureBead(id, { kind: "middle", label: transfer.key });
    middles.set(id, { ...transfer, id });
    if (!followers.has(transfer.sourceID)) followers.set(transfer.sourceID, []);
    followers.get(transfer.sourceID).push(id);
  }

  const successors = new Map();
  const predecessors = new Map();
  for (const id of beads.keys()) {
    successors.set(id, new Map());
    predecessors.set(id, new Map());
  }
  // Keep ordering constraints separate from the positioning algorithm. A
  // future fixed-clock layout can use the observations without treating pixel
  // offsets, HEAD, or autoplay controls as protocol clock events.
  function constrain(previous, next, gap) {
    if (previous === next || !beads.has(previous) || !beads.has(next)) return;
    const minimum = Math.max(gap, successors.get(previous).get(next) ?? 0);
    successors.get(previous).set(next, minimum);
    predecessors.get(next).set(previous, minimum);
  }
  const hidden = id => compactTypes && beads.get(id)?.kind === "type";
  for (const order of orders.values()) {
    for (let index = 1; index < order.length; index++) {
      const previous = order[index - 1], next = order[index];
      constrain(previous, next, hidden(previous) || hidden(next) ? 0 : layout.beadGap);
    }
    // Hidden Type events still order their neighbours, but consume no width.
    // Keep visible beads apart along this same actor order, never across rows.
    let visible;
    for (const id of order) {
      if (hidden(id)) continue;
      if (visible) constrain(visible, id, layout.beadGap);
      visible = id;
    }
  }
  for (const bead of beads.values()) {
    if (bead.kind === "transfer-target") constrain(bead.anchorID, bead.id, layout.beadGap);
  }
  if (timeMode === "global") {
    for (const key of received) constrain(`send:${key}`, `receive:${key}`, 0);
    for (const middle of middles.values()) {
      constrain(middle.sourceID, middle.id, Math.max(0, state.labelOffsets.get(middle.key)?.x ?? 0));
      // A pending destination is still only a placeholder. Keep its arrow
      // pointing forward without recording a delivery or ordering choices.
      constrain(middle.id, middle.targetID, middle.delivered ? 0 : layout.beadGap);
    }
  }

  const indegree = new Map([...predecessors].map(([id, values]) => [id, values.size]));
  const queue = [...beads.keys()].filter(id => indegree.get(id) === 0);
  const topological = [];
  for (let cursor = 0; cursor < queue.length; cursor++) {
    const id = queue[cursor];
    topological.push(id);
    for (const next of successors.get(id).keys()) {
      indegree.set(next, indegree.get(next) - 1);
      if (indegree.get(next) === 0) queue.push(next);
    }
  }
  if (topological.length !== beads.size) {
    throw new Error("timeline bead ordering contains a causal cycle");
  }

  return {
    beads,
    middles,
    followers,
    timeMode,
    beadByOccurrence,
    actors,
    histories,
    listens,
    orders,
    successors,
    predecessors,
    topological,
  };
}

function initializePositions(model, state) {
  let changed = false;
  for (const [id, bead] of model.beads) {
    if (bead.kind === "middle" || bead.kind === "transfer-target") continue;
    if (Number.isFinite(state.positions.get(id))) continue;
    let x = layout.origin;
    if (bead.creationEndpoint) {
      const info = model.actors.get(bead.creationEndpoint);
      x = state.positions.get(bead.kind === "listen" || info?.actor.emulated ? info?.horizonID : info?.headID) ?? layout.origin;
    } else if (bead.kind === "horizon") {
      const endpointID = id.slice("horizon:".length);
      x = (state.positions.get(model.actors.get(endpointID)?.headID) ?? layout.origin) + layout.beadGap;
    } else if (bead.kind === "emulator-source") {
      x = state.positions.get(bead.anchorID) ?? layout.origin;
    }
    state.positions.set(id, x);
    changed = true;
  }
  return changed;
}

function initializeTransferTargets(model, state) {
  let changed = false;
  for (const [id, bead] of model.beads) {
    if (bead.kind !== "transfer-target" || Number.isFinite(state.positions.get(id))) continue;
    // The ordinary history/horizon layout is settled first, so initial gaps
    // remain visible even when that first layout pushed the horizon right.
    state.positions.set(id, (state.positions.get(bead.anchorID) ?? layout.origin) + bead.initialOffset);
    changed = true;
  }
  return changed;
}

function refreshMiddleConstraint(model, middle, offset) {
  if (model.timeMode !== "global") return;
  const gap = Math.max(0, offset.x);
  model.successors.get(middle.sourceID).set(middle.id, gap);
  model.predecessors.get(middle.id).set(middle.sourceID, gap);
}

function initializeMiddles(model, state) {
  let changed = false;
  for (const middle of model.middles.values()) {
    const source = state.positions.get(middle.sourceID);
    const target = state.positions.get(middle.targetID);
    let offset = state.labelOffsets.get(middle.key);
    if (!offset) {
      // Give a new pending arrow room even when the recipient's horizon is
      // left of the source. The ordinary pushing pass moves its target ahead.
      const minimum = model.timeMode === "global" && !middle.delivered ? layout.beadGap : -Infinity;
      offset = { x: Math.max(minimum, (target - source) / 2), y: null };
      state.labelOffsets.set(middle.key, offset);
      changed = true;
    }
    if (model.timeMode === "global" && offset.x < 0) {
      offset.x = 0;
      changed = true;
    }
    if (state.positions.get(middle.id) !== source + offset.x) changed = true;
    state.positions.set(middle.id, source + offset.x);
    refreshMiddleConstraint(model, middle, offset);
  }
  return changed;
}

// A source and its attached middle points move together, including when that
// source is pushed by another bead. Moving a middle explicitly edits its offset.
function positionWithFollowers(model, state, id, x) {
  const moved = [id];
  state.positions.set(id, x);
  for (const follower of model.followers.get(id) ?? []) {
    const middle = model.middles.get(follower);
    const offset = state.labelOffsets.get(middle.key);
    if (!offset) continue;
    const next = x + offset.x;
    if (state.positions.get(follower) === next) continue;
    state.positions.set(follower, next);
    moved.push(follower);
  }
  return moved;
}

function enforceMinimumDistance(model, state) {
  let changed = false;
  for (const id of model.topological) {
    const x = state.positions.get(id);
    if (!Number.isFinite(x)) continue;
    for (const [next, gap] of model.successors.get(id)) {
      if (!Number.isFinite(state.positions.get(next))) continue;
      const minimum = x + gap;
      if (state.positions.get(next) >= minimum) continue;
      positionWithFollowers(model, state, next, minimum);
      changed = true;
    }
  }
  return changed;
}

function moveRight(model, state, beadID, desired) {
  const queue = positionWithFollowers(model, state, beadID, desired);
  for (let cursor = 0; cursor < queue.length; cursor++) {
    const id = queue[cursor];
    const x = state.positions.get(id);
    for (const [next, gap] of model.successors.get(id) ?? []) {
      const minimum = x + gap;
      if (state.positions.get(next) >= minimum) continue;
      queue.push(...positionWithFollowers(model, state, next, minimum));
    }
  }
}

function moveLeft(model, state, beadID, desired) {
  const queue = positionWithFollowers(model, state, beadID, desired);
  for (let cursor = 0; cursor < queue.length; cursor++) {
    const id = queue[cursor];
    const x = state.positions.get(id);
    for (const [previous, gap] of model.predecessors.get(id) ?? []) {
      const maximum = x - gap;
      if (state.positions.get(previous) <= maximum) continue;
      const pushed = positionWithFollowers(model, state, previous, maximum);
      queue.push(...pushed);
    }
  }
  // Coordinates may extend to the left of zero. The viewport fits the result;
  // only causal predecessors and source-relative followers constrain a drag.
}

function moveBead(model, state, move) {
  if (!move || !model.beads.has(move.id) || !Number.isFinite(move.x)) return false;
  const current = state.positions.get(move.id);
  const middle = model.middles.get(move.id);
  if (middle) {
    const offset = state.labelOffsets.get(middle.key);
    offset.x = move.x - state.positions.get(middle.sourceID);
    if (model.timeMode === "global") offset.x = Math.max(0, offset.x);
    refreshMiddleConstraint(model, middle, offset);
  }
  if (move.x === current) return false;
  if (move.x > current) moveRight(model, state, move.id, move.x);
  else moveLeft(model, state, move.id, move.x);
  return true;
}

// A change of spacing must also shrink an existing layout. Preserve each
// bead's extra space beyond its predecessor bounds rather than clearing drags
// or repeatedly subtracting pixels. The same slack expands it again.
function reflowSpacing(previous, model, state) {
  const oldPositions = new Map(state.positions);
  const lowerBound = (graph, positions, id) => {
    let lower = -Infinity;
    for (const [predecessor, gap] of graph.predecessors.get(id) ?? []) {
      const x = positions.get(predecessor);
      if (Number.isFinite(x)) lower = Math.max(lower, x + gap);
    }
    // A root has no predecessor bound. Keep its chosen world coordinate,
    // including a negative one, when showing or hiding setup events.
    return Number.isFinite(lower) ? lower : oldPositions.get(id) ?? layout.origin;
  };
  for (const id of model.topological) {
    const oldX = oldPositions.get(id);
    if (!Number.isFinite(oldX)) continue;
    const middle = model.middles.get(id);
    if (middle) {
      // Midpoints follow their source; they do not acquire independent slack.
      const offset = state.labelOffsets.get(middle.key);
      if (offset) state.positions.set(id, state.positions.get(middle.sourceID) + offset.x);
      continue;
    }
    const slack = Math.max(0, oldX - lowerBound(previous, oldPositions, id));
    state.positions.set(id, lowerBound(model, state.positions, id) + slack);
  }
}

export function buildCausalLayout(current, state, move = null, { timeMode = "local", compactTypes = false } = {}) {
  if (timeMode !== "local" && timeMode !== "global") throw new Error(`unknown timeline time mode: ${timeMode}`);
  const model = buildBeadModel(current, timeMode, state, compactTypes);
  let stateChanged = state.compactTypes !== compactTypes;
  if (stateChanged) {
    reflowSpacing(buildBeadModel(current, timeMode, state, state.compactTypes), model, state);
    state.compactTypes = compactTypes;
  }
  stateChanged = initializePositions(model, state) || stateChanged;
  stateChanged = enforceMinimumDistance(model, state) || stateChanged;
  stateChanged = initializeTransferTargets(model, state) || stateChanged;
  stateChanged = initializeMiddles(model, state) || stateChanged;
  stateChanged = enforceMinimumDistance(model, state) || stateChanged;
  stateChanged = moveBead(model, state, move) || stateChanged;
  if (move) stateChanged = enforceMinimumDistance(model, state) || stateChanged;
  for (const middle of model.middles.values()) {
    state.labelOffsets.get(middle.key).x = state.positions.get(middle.id) - state.positions.get(middle.sourceID);
  }

  const positions = new Map();
  for (const [occurrence, beadID] of model.beadByOccurrence) {
    positions.set(occurrence, state.positions.get(beadID));
  }

  const persisted = new Map();
  const autoplay = new Map();
  const play = new Map();
  const horizon = new Map();
  const start = new Map();
  const end = new Map();
  let extent = layout.origin + layout.column;
  for (const [endpointID, info] of model.actors) {
    const order = model.orders.get(endpointID) ?? [];
    const xs = order.map(id => state.positions.get(id) ?? layout.origin);
    autoplay.set(endpointID, state.positions.get(info.autoplayID));
    play.set(endpointID, state.positions.get(info.headID));
    persisted.set(endpointID, state.positions.get(info.persistID));
    if (info.actor.replaying && !info.actor.emulated) {
      // Replay walks the retained log. Its cursor is an overlay, so moving it
      // backwards cannot reorder or shift the durable future it reconstructs.
      let previous = state.positions.get(info.autoplayID) ?? layout.origin;
      let next = state.positions.get(info.headID) ?? previous + layout.beadGap;
      for (const item of info.actor.history) {
        if (["activate", "listen", "terminate"].includes(item.event.kind)) continue;
        const x = positions.get(occurrenceKey(info.actor, item));
        if (!Number.isFinite(x)) continue;
        if (item.index < info.actor.replayPosition) previous = Math.max(previous, x);
        else next = Math.min(next, x);
      }
      play.set(endpointID, next > previous ? (previous + next) / 2 : previous + layout.beadGap / 2);
    }
    horizon.set(endpointID, state.positions.get(info.horizonID));
    start.set(endpointID, Math.min(...xs, layout.origin) - 18);
    end.set(endpointID, Math.max(...xs, layout.origin));
  }
  for (const id of model.beads.keys()) extent = Math.max(extent, state.positions.get(id) ?? layout.origin);

  return {
    positions,
    persisted,
    autoplay,
    play,
    horizon,
    start,
    end,
    extent,
    histories: model.histories,
    listens: model.listens,
    beads: model.beads,
    middles: model.middles,
    beadByOccurrence: model.beadByOccurrence,
    orders: model.orders,
    actors: model.actors,
    stateChanged,
  };
}

// Discard layout identities belonging only to lost work, including positions
// which would otherwise be inherited by a new event reusing a history index.
export function pruneLostHistory(previous, current, state) {
  if (!previous || previous.runID !== current.runID) return;
  const before = buildBeadModel(previous, "local");
  const after = buildBeadModel(current, "local");
  // A selected choice becomes a real shared Output/parent-ingress bead. Carry
  // its placement across that identity change, and back during receiver replay.
  // Do this only on a transition: a later move of the real bead must win over
  // any old placeholder position.
  for (const [id, middle] of after.middles) {
    const old = before.middles.get(id);
    if (!old || old.targetID === middle.targetID) continue;
    const x = state.positions.get(old.targetID);
    if (Number.isFinite(x)) state.positions.set(middle.targetID, x);
  }
  for (const id of before.beads.keys()) {
    if (after.beads.has(id)) continue;
    state.positions.delete(id);
    if (id.startsWith("send:")) state.labelOffsets.delete(id.slice(5));
    const middle = before.middles.get(id);
    if (middle && !after.beads.has(middle.sourceID)) state.labelOffsets.delete(middle.key);
  }
  const previousActors = new Map(previous.actors.map(actor => [endpointKey(actor.endpoint), actor]));
  for (const actor of current.actors) {
    const old = previousActors.get(endpointKey(actor.endpoint));
    if (!old || actor.history.length >= old.history.length) continue;
    state.positions.delete(headBeadID(actor.endpoint));
    state.positions.delete(horizonBeadID(actor.endpoint));
  }
}
