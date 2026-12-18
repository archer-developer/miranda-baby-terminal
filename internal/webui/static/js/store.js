// Per-child, per-screen in-memory store (spec §4.1): stale-while-revalidate
// so tab switches never show skeletons again; cleared on logout and on
// reload (it is memory-only — the terminal persists no domain data, C3).
// Device preferences live in localStorage under the §4.1 keys only.
import * as api from "./api.js";

const CHILD_KEY = "baby-terminal-child";
const UNDO_KEY = "baby-terminal-undo";

let session = null; // {user, children}
let childId = "";
const data = new Map(); // `${child}/${screen}` → value
const readOnly = new Set(); // children marked read-only this session (S-50)
const listeners = new Map(); // event → Set<fn>

export function on(event, fn) {
  if (!listeners.has(event)) listeners.set(event, new Set());
  listeners.get(event).add(fn);
  return () => listeners.get(event)?.delete(fn);
}

export function emit(event, payload) {
  for (const fn of listeners.get(event) || []) fn(payload);
}

export function getSession() {
  return session;
}

export function children() {
  return session?.children || [];
}

export function currentChild() {
  return children().find((c) => c.id === childId) || null;
}

export function setSession(sess) {
  session = sess;
  const stored = localStorage.getItem(CHILD_KEY);
  const visible = sess?.children || [];
  const pick = visible.find((c) => c.id === stored) || visible[0];
  childId = pick?.id || "";
  api.setChild(childId);
  emit("session", session);
}

/** Child switch (§5.5): sheets close, stale responses are discarded by
 *  the child-bound fetch keys, the undo toast disappears. */
export function selectChild(id) {
  if (id === childId) return;
  if (!children().some((c) => c.id === id)) return;
  childId = id;
  api.setChild(id);
  try {
    localStorage.setItem(CHILD_KEY, id);
  } catch {
    /* restricted storage */
  }
  emit("child", id);
}

export function get(screen) {
  return data.get(`${childId}/${screen}`);
}

export function set(screen, value) {
  data.set(`${childId}/${screen}`, value);
  emit(`update:${screen}`, value);
}

export function has(screen) {
  return data.has(`${childId}/${screen}`);
}

export function clear() {
  data.clear();
  readOnly.clear();
  session = null;
  childId = "";
  daysDate = "";
  api.setChild("");
}

export function isReadOnly(child = childId) {
  return readOnly.has(child);
}

export function markReadOnly(child) {
  readOnly.add(child);
  emit("readonly", child);
}

// The read screens and their endpoints (§3.2). Writes refresh state
// plus days when it is already in the store (§5.7).
const ENDPOINTS = { state: "/api/state", days: "/api/days", medcard: "/api/medcard", album: "/api/photos" };

// The Day screen's selected newer date (?date=, §5.4); "" is the default
// today/yesterday pair. Memory-only, like the rest of the store (C3).
let daysDate = "";

export function getDaysDate() {
  return daysDate;
}

export function setDaysDate(date) {
  daysDate = date || "";
}

export async function refresh(screen) {
  let path = ENDPOINTS[screen];
  if (!path || !childId) return;
  const boundDate = screen === "days" ? daysDate : "";
  if (screen === "days" && daysDate) path += "?date=" + encodeURIComponent(daysDate);
  const boundChild = childId;
  try {
    const value = await api.get(path, { key: `${boundChild}/${screen}/${boundDate}` });
    // Discard a response for a child other than the current one (§5.5),
    // or for a days date the user has already navigated away from.
    if (boundChild !== childId) return;
    if (screen === "days" && boundDate !== daysDate) return;
    set(screen, value);
    return value;
  } catch (err) {
    if (err.name === "AbortError") return;
    if (err.status === 403) emit("no-access", boundChild);
    throw err;
  }
}

export async function refreshAfterWrite() {
  await refresh("state").catch(() => {});
  if (has("days")) await refresh("days").catch(() => {});
}

// --- device preferences (§4.1) ---

export function undoEnabled() {
  return localStorage.getItem(UNDO_KEY) !== "off"; // default on
}

export function setUndo(on) {
  try {
    localStorage.setItem(UNDO_KEY, on ? "on" : "off");
  } catch {
    /* restricted storage */
  }
  emit("undo-pref", on);
}
