// Resolve API requests beside the browser module, whether the explorer is
// standalone or mounted below an opaque portal run URL.
export function createRunConnection({
  baseURL = new URL(".", import.meta.url),
  fetch = globalThis.fetch.bind(globalThis),
  setTimeout = globalThis.setTimeout.bind(globalThis),
  clearTimeout = globalThis.clearTimeout.bind(globalThis),
  onExpired = () => {},
} = {}) {
  let expired = false;
  let heartbeatActive = false;
  let heartbeatPending = false;
  let heartbeatTimer = null;

  function stopHeartbeat() {
    heartbeatActive = false;
    if (heartbeatTimer !== null) clearTimeout(heartbeatTimer);
    heartbeatTimer = null;
  }

  async function request(path, options) {
    if (expired) throw new Error("This interaction has expired.");
    const response = await fetch(new URL(path.replace(/^\/+/, ""), baseURL), options);
    if (response.status === 410 && !expired) {
      expired = true;
      stopHeartbeat();
      onExpired();
    }
    return response;
  }

  function scheduleHeartbeat() {
    if (!heartbeatActive || expired || heartbeatPending || heartbeatTimer !== null) return;
    heartbeatTimer = setTimeout(heartbeat, 60_000);
  }

  async function heartbeat() {
    heartbeatTimer = null;
    heartbeatPending = true;
    try {
      const response = await request("/api/heartbeat", { method: "POST", cache: "no-store" });
      // An older or unavailable standalone endpoint should not cause retries.
      if (!response.ok) stopHeartbeat();
    } catch {
      // A temporary network failure can wait until the next minute.
    } finally {
      heartbeatPending = false;
      scheduleHeartbeat();
    }
  }

  return {
    request,
    get expired() { return expired; },
    startHeartbeat({ immediate = false } = {}) {
      heartbeatActive = true;
      if (immediate && !expired && !heartbeatPending) {
        if (heartbeatTimer !== null) clearTimeout(heartbeatTimer);
        void heartbeat();
        return;
      }
      scheduleHeartbeat();
    },
    stopHeartbeat,
  };
}
