// The per-install device id (localStorage baby-terminal-device): a random
// opaque string sent as X-Device-Id on every API call. The backend uses it
// only to avoid notifying the device that made a change (push, spec rev 5);
// it identifies no person and carries no data.
const KEY = "baby-terminal-device";

let cached = "";

export function deviceId() {
  if (cached) return cached;
  try {
    cached = localStorage.getItem(KEY) || "";
  } catch {
    /* storage blocked — fall through to an in-memory id */
  }
  if (!cached) {
    cached = crypto.randomUUID();
    try {
      localStorage.setItem(KEY, cached);
    } catch {
      /* the id then lives for this page load only; the worst case is one
         notification for a change this tab made */
    }
  }
  return cached;
}
