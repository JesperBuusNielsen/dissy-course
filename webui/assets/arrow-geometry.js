// The middle point is a real point on both curve segments, not a Bezier
// control handle. Its coordinates are diagram state, never protocol events.
export function arrowSegments(source, middle, target) {
  const direction = target.x < source.x ? -1 : 1;
  const firstBend = Math.abs(middle.x - source.x) * .42;
  const lastBend = Math.abs(target.x - middle.x) * .42;
  return {
    first: `M ${source.x} ${source.y} C ${source.x + direction * firstBend} ${source.y}, ${middle.x - direction * firstBend} ${middle.y}, ${middle.x} ${middle.y}`,
    last: `M ${middle.x} ${middle.y} C ${middle.x + direction * lastBend} ${middle.y}, ${target.x - direction * lastBend} ${target.y}, ${target.x} ${target.y}`,
  };
}

export function receiverGapY(source, target, rows) {
  const parties = new Map();
  for (const row of rows) {
    if (row.type !== "actor") continue;
    const id = row.actor.endpoint.party;
    const bounds = parties.get(id) ?? { first: row.y, last: row.y };
    bounds.first = Math.min(bounds.first, row.y);
    bounds.last = Math.max(bounds.last, row.y);
    parties.set(id, bounds);
  }
  const ordered = [...parties.entries()].sort((a, b) => a[1].first - b[1].first);
  const index = ordered.findIndex(([party]) => party === target.party);
  const receiver = ordered[index]?.[1];
  if (source.party === target.party && source.y === target.y) return source.y - 42;
  if (!receiver || source.party === target.party) return (source.y + target.y) / 2;
  if (source.y < target.y && index > 0) return (ordered[index - 1][1].last + receiver.first) / 2;
  if (source.y > target.y && index + 1 < ordered.length) return (receiver.last + ordered[index + 1][1].first) / 2;
  return (source.y + target.y) / 2;
}
