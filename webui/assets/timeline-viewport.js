// World coordinates may extend left of zero. Growing the canvas must not move
// the world under an ongoing drag or change any saved bead coordinates.
export function fitTimelineViewport(bounds, { right, height, viewportWidth = 0,
  previousLeft = null, scrollLeft = 0 }) {
  const left = Math.min(previousLeft ?? 0, 0, Math.floor(bounds.x) - 12);
  right = Math.max(right, Math.ceil(bounds.x + bounds.width) + 12, left + viewportWidth);
  const top = Math.min(0, Math.floor(bounds.y) - 12);
  const bottom = Math.max(height, Math.ceil(bounds.y + bounds.height) + 12);
  return {
    left, right, top, width: right - left, height: bottom - top,
    // On first load show the fitted left edge. Later growth preserves the
    // visible world position, with the new space available by scrolling left.
    scrollLeft: previousLeft === null ? 0 : scrollLeft + previousLeft - left,
  };
}
