// Live journal updates: one app-lifetime WebSocket to /ws/state, fed by
// the card's journal-change SSE stream via the BFF (card ADR 015). The
// messages are thin invalidation signals — this module never renders data
// itself, it only asks the store to refetch the affected screens, so all
// derivation stays in the existing REST paths (spec C3).
//
// Reconnect mechanics mirror miranda's reconnecting-ws.js: capped
// exponential backoff, a cheap /api/session probe on every close (a dead
// session then follows the app's own 401 path), and a full refetch on
// every open — a reconnect may have missed changes, exactly like the
// server's "resync" message. The manual refresh triggers (§5.7) stay as
// the fallback when this channel is down.
import * as store from "./store.js";
import * as api from "./api.js";

const RECONNECT_BASE_MS = 2000;
const RECONNECT_MAX_MS = 30000;
const REFRESH_DEBOUNCE_MS = 300;

let active = false;
let socket = null;
let reconnectDelay = RECONNECT_BASE_MS;
let refreshTimer = null;
let pendingKinds = new Set();
let pendingAll = false;

export function start() {
  if (active) return;
  active = true;
  store.emit("ws", false); // connecting until the first open
  open();
}

export function stop() {
  active = false;
  clearTimeout(refreshTimer);
  refreshTimer = null;
  socket?.close();
  socket = null;
  store.emit("ws", false);
}

function wsURL() {
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${location.host}/ws/state`;
}

function open() {
  if (!active) return;
  const ws = new WebSocket(wsURL());
  socket = ws;

  ws.onopen = () => {
    reconnectDelay = RECONNECT_BASE_MS;
    store.emit("ws", true);
    scheduleRefresh(true); // a (re)connect may have missed changes
  };
  ws.onclose = () => {
    if (socket === ws) socket = null;
    if (!active) return;
    store.emit("ws", false);
    // Same probe as miranda: if the session really died, api.js's own 401
    // handling shows the re-login overlay / redirects; nothing to do here.
    api.get("/api/session").catch(() => {});
    const delay = reconnectDelay;
    reconnectDelay = Math.min(reconnectDelay * 2, RECONNECT_MAX_MS);
    setTimeout(open, delay);
  };
  ws.onerror = () => ws.close();
  ws.onmessage = (event) => {
    let msg;
    try {
      msg = JSON.parse(event.data);
    } catch {
      return; // malformed frames are dropped, miranda's driver does the same
    }
    if (msg.type === "resync") {
      scheduleRefresh(true);
      return;
    }
    if (msg.type !== "changed") return;
    // Every screen shows the current child only; another child's change
    // costs nothing until the user switches to it (the switch refreshes).
    if (msg.child && msg.child !== store.currentChild()?.id) return;
    pendingKinds.add(msg.kind);
    scheduleRefresh(false);
  };
}

// Coalesce a burst of signals (one voice command can log several entries)
// into one refetch pass. Hidden tabs skip it — the visibilitychange
// trigger refreshes on return.
function scheduleRefresh(all) {
  pendingAll = pendingAll || all;
  if (refreshTimer) return;
  refreshTimer = setTimeout(() => {
    refreshTimer = null;
    const kinds = pendingKinds;
    const every = pendingAll;
    pendingKinds = new Set();
    pendingAll = false;
    if (!active || document.visibilityState !== "visible" || !store.getSession()) return;
    store.refresh("state").catch(() => {});
    if (store.has("days")) store.refresh("days").catch(() => {});
    if ((every || kinds.has("vital_signs")) && store.has("medcard")) {
      store.refresh("medcard").catch(() => {});
    }
  }, REFRESH_DEBOUNCE_MS);
}