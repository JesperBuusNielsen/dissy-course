// Background persistence and launcher-controlled lecture playback can change
// history without a browser action. Refresh only while that work is pending;
// an older read must never undo a newer action response or a reset.
export function createPersistenceRefresh({
  current, load, apply, blocked = () => false, onError = () => {},
  setTimeout = globalThis.setTimeout.bind(globalThis),
}) {
  let timer = null;
  let loading = false;

  function pending(view) {
    return !view?.failure && !view?.breakdown
      && Boolean(view?.persistencePending || view?.lecturePlayback?.running);
  }

  function schedule() {
    const view = current();
    if (timer !== null || loading || !pending(view)) return;
    timer = setTimeout(refresh, 100);
  }

  async function refresh() {
    timer = null;
    if (blocked()) {
      schedule();
      return;
    }
    const before = current();
    if (!pending(before)) return;
    loading = true;
    try {
      const next = await load();
      const now = current();
      if (!blocked() && now?.runID === before.runID && now.revision === before.revision) {
        apply(next);
      }
    } catch (error) {
      onError(error);
    } finally {
      loading = false;
      schedule();
    }
  }

  return { schedule };
}
