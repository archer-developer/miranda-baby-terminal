// The browser's only door to the backend: JSON in/out, the selected child
// appended server-side-checked, request coalescing + supersede (§5.7), the
// global progress bar (C7), and the spec's error semantics as events:
//   401            → "baby:unauthorized" (re-login overlay, S-56)
//   403 NO_ACCESS  → "baby:readonly" for write routes (S-50)
//   502            → "baby:upstream" down/up (§7.5 banner)
// Every request carries X-Device-Id (device.js) so the backend can skip the
// writing device when it sends push notifications.
// The login page does NOT import this module: its own 401s (wrong
// password) must stay on the page, miranda's auth-fetch split.

import { deviceId } from "./device.js";

let childId = "";
let inFlight = 0;
const pending = new Map(); // coalescing key → {promise, controller}

export class ApiError extends Error {
  constructor(status, code, message, details) {
    super(message || code);
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

export function setChild(id) {
  childId = id;
}

export function getChild() {
  return childId;
}

function progressBar(delta) {
  inFlight += delta;
  const bar = document.getElementById("progress-bar");
  if (!bar) return;
  bar.classList.toggle("scale-x-100", inFlight > 0);
  bar.classList.toggle("scale-x-0", inFlight <= 0);
}

function withChild(path) {
  if (!childId) return path;
  return path + (path.includes("?") ? "&" : "?") + "child=" + encodeURIComponent(childId);
}

/** request(method, path, {body, key, write}) — identical concurrent GETs
 *  coalesce; a new request with the same key aborts the superseded one.
 *  A FormData body (photo upload) is sent as multipart: the browser sets
 *  the boundary header itself. Concurrent uploads need distinct keys. */
export async function request(method, path, { body, key, write = false } = {}) {
  const url = method === "GET" || write ? withChild(path) : path;
  const coalesceKey = key || `${method} ${url}`;

  if (method === "GET" && pending.has(coalesceKey)) {
    return pending.get(coalesceKey).promise;
  }

  const controller = new AbortController();
  const prev = pending.get(coalesceKey);
  if (prev) prev.controller.abort(); // superseded (§5.7)

  const isForm = body instanceof FormData;
  progressBar(1);
  const promise = (async () => {
    let res;
    try {
      res = await fetch(url, {
        method,
        headers: {
          "X-Device-Id": deviceId(),
          ...(body !== undefined && !isForm ? { "Content-Type": "application/json" } : {}),
        },
        body: body === undefined || isForm ? body : JSON.stringify(body),
        signal: controller.signal,
      });
    } catch (err) {
      if (err.name === "AbortError") throw err;
      // Network failure (offline): surface as a 502-shaped error so the
      // banner logic treats it like an upstream outage.
      throw new ApiError(0, "NETWORK", "offline");
    } finally {
      progressBar(-1);
      if (pending.get(coalesceKey)?.controller === controller) pending.delete(coalesceKey);
    }

    if (res.status === 401) {
      window.dispatchEvent(new CustomEvent("baby:unauthorized"));
      throw new ApiError(401, "UNAUTHENTICATED", "sign in required");
    }

    let data = null;
    const text = await res.text();
    if (text) {
      try {
        data = JSON.parse(text);
      } catch {
        data = null;
      }
    }

    if (!res.ok) {
      const e = data?.error || {};
      const err = new ApiError(res.status, e.code || "HTTP_" + res.status, e.message, e.details);
      if (res.status === 403 && e.code === "NO_ACCESS" && write) {
        window.dispatchEvent(new CustomEvent("baby:readonly", { detail: childId }));
      }
      if (res.status === 502) {
        window.dispatchEvent(new CustomEvent("baby:upstream", { detail: { down: true, code: e.code } }));
      }
      throw err;
    }

    if (res.status !== 204) {
      window.dispatchEvent(new CustomEvent("baby:upstream", { detail: { down: false } }));
    }
    return data;
  })();

  pending.set(coalesceKey, { promise, controller });
  promise.catch(() => {}); // unhandled-rejection guard for superseded calls
  return promise;
}

export const get = (path, opts) => request("GET", path, opts);
export const post = (path, body, opts = {}) => request("POST", path, { ...opts, body, write: true });
export const del = (path, opts = {}) => request("DELETE", path, { ...opts, write: true });
