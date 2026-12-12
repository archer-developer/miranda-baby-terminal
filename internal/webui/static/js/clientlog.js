// Client action log (C8, S-60): batches events and flushes on
// visibilitychange → hidden (§5.8), on beforeunload, and at the 50-event
// server cap. Best-effort: a failed flush drops the batch silently —
// logging must never break the UI.
import { getChild } from "./api.js";

const CAP = 50;
let queue = [];
let screen = "main";

export function setScreen(name) {
  screen = name;
}

export function log(action, details) {
  queue.push({
    ts: new Date().toISOString(),
    screen,
    action,
    child: getChild() || undefined,
    details,
  });
  if (queue.length >= CAP) flush();
}

export function flush() {
  if (queue.length === 0) return;
  const events = queue.slice(0, CAP);
  queue = queue.slice(CAP);
  const body = JSON.stringify({ events });
  // keepalive lets the flush survive page unload; sendBeacon is the
  // fallback for browsers without keepalive fetch.
  if (navigator.sendBeacon) {
    navigator.sendBeacon("/api/client-log", new Blob([body], { type: "application/json" }));
  } else {
    fetch("/api/client-log", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body,
      keepalive: true,
    }).catch(() => {});
  }
}

document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "hidden") flush();
});
window.addEventListener("beforeunload", flush);
