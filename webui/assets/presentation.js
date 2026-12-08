// Formatting is display-only. The original JSON remains the hover text even
// when a locally registered Go formatter supplies a short pretty label.
export function bodyPresentation(event, verbose = true) {
  const body = event?.body;
  const json = body === undefined ? "" : JSON.stringify(body);
  const pretty = typeof event?.pretty === "string" && event.pretty !== "" ? event.pretty : null;
  const shortJSON = json !== "" && json.length <= 28;
  const midOnly = !verbose && typeof body !== "string" && pretty === null && !shortJSON;
  const compact = midOnly ? "" : !verbose && pretty !== null ? pretty
    : typeof body === "string" ? body : json;
  const truncated = compact.length > 28;
  return { text: truncated ? `${compact.slice(0, 25)}…` : compact, json, midOnly, truncated };
}

// Durable retirement withdraws fresh work, not reconstruction of retained
// history. Manual Play and Auto step must use the same replay exception.
export function actorControlState(actor) {
  const replaying = Boolean(actor.replaying && !actor.emulated);
  const stopped = Boolean((actor.retired || actor.terminated) && !replaying);
  return {
    replaying,
    stopped,
    mayStep: Boolean(!actor.failed && !actor.emulated && !stopped && actor.stepable),
    mayAutoplay: Boolean(!actor.failed && !stopped && (!actor.controlled || replaying)),
  };
}

// Diagnostics decorate existing history positions; they are not execution
// events or movable beads. Activate has no bead, so use the gap around it.
export function decodingWarningMarkers(history, positionFor, headX) {
  const positioned = item => item.event.kind !== "listen" && Number.isFinite(positionFor(item));
  return history.flatMap((item, index) => {
    if (!item.warnings?.length) return [];
    let x = positionFor(item);
    if (!Number.isFinite(x)) {
      const before = history.slice(0, index).findLast(positioned);
      const after = history.slice(index + 1).find(positioned);
      const left = before ? positionFor(before) : undefined;
      const right = after ? positionFor(after) : headX;
      x = Number.isFinite(left) ? (left + right) / 2 : right;
    }
    const details = item.warnings.map(warning =>
      `${warning.external ? "Party read" : "Actor read"}: ${warning.read} as ${warning.type}\n${warning.message}`);
    return [{ x, title: `Default value used · ${item.event.kind} #${item.index + 1}\n${details.join("\n\n")}` }];
  });
}
