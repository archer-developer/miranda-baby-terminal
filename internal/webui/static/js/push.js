// Web Push enrolment (spec rev 5). The server decides what to announce and
// in which language; this module only owns the device side: ask permission,
// subscribe through the service worker, register/unregister the
// subscription with the BFF, and keep it fresh.
//
// The "on" flag (localStorage baby-terminal-push) is the user's explicit
// opt-in for THIS device. sync() acts only when it is set, so a different
// parent logging in on a shared device is never subscribed silently, and
// logout clears it.
import * as api from "./api.js";

const FLAG = "baby-terminal-push";

function flagOn() {
  try {
    return localStorage.getItem(FLAG) === "on";
  } catch {
    return false;
  }
}

function setFlag(on) {
  try {
    if (on) localStorage.setItem(FLAG, "on");
    else localStorage.removeItem(FLAG);
  } catch {
    /* preference only */
  }
}

export function supported() {
  return "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
}

// VAPID keys travel as URL-safe base64; pushManager wants raw bytes.
function keyBytes(b64) {
  const pad = "=".repeat((4 - (b64.length % 4)) % 4);
  const raw = atob((b64 + pad).replace(/-/g, "+").replace(/_/g, "/"));
  return Uint8Array.from(raw, (c) => c.charCodeAt(0));
}

async function registration() {
  return navigator.serviceWorker.ready;
}

async function currentSubscription() {
  return (await registration()).pushManager.getSubscription();
}

function toBody(sub) {
  const json = sub.toJSON();
  return {
    endpoint: json.endpoint,
    keys: { p256dh: json.keys?.p256dh || "", auth: json.keys?.auth || "" },
    lang: document.documentElement.lang || "ru",
  };
}

/** status() → {state}: "unsupported" | "unavailable" (server has no push) |
 *  "denied" | "on" | "off". */
export async function status() {
  if (!supported()) return { state: "unsupported" };
  let cfg;
  try {
    cfg = await api.get("/api/push/config");
  } catch {
    return { state: "unavailable" };
  }
  if (!cfg?.enabled) return { state: "unavailable" };
  if (Notification.permission === "denied") return { state: "denied" };
  const sub = await currentSubscription();
  return { state: sub && flagOn() ? "on" : "off" };
}

/** enable() asks permission (must run from a user gesture), subscribes and
 *  registers. Returns the resulting state, or throws on a server failure. */
export async function enable() {
  if (!supported()) return "unsupported";
  const cfg = await api.get("/api/push/config");
  if (!cfg?.enabled) return "unavailable";
  const permission = await Notification.requestPermission();
  if (permission !== "granted") return permission === "denied" ? "denied" : "off";

  const reg = await registration();
  const sub =
    (await reg.pushManager.getSubscription()) ||
    (await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: keyBytes(cfg.publicKey) }));
  await api.request("PUT", "/api/push/subscription", { body: toBody(sub) });
  setFlag(true);
  return "on";
}

/** disable() removes the registration server-side and the browser
 *  subscription, and clears the opt-in. */
export async function disable() {
  setFlag(false);
  if (!supported()) return;
  const sub = await currentSubscription();
  if (!sub) return;
  try {
    await api.request("DELETE", "/api/push/subscription", { body: { endpoint: sub.endpoint } });
  } finally {
    await sub.unsubscribe();
  }
}

/** sync() re-registers an already-enabled device (fresh language, new
 *  owner after a re-login, a rotated endpoint). Never prompts. */
export async function sync() {
  if (!flagOn() || !supported() || Notification.permission !== "granted") return;
  try {
    const sub = await currentSubscription();
    if (sub) await api.request("PUT", "/api/push/subscription", { body: toBody(sub) });
  } catch {
    /* best effort — the next app open retries */
  }
}
