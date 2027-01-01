// Main-screen banners (config `banners`, delivered with /api/session). A tap
// dismisses one; it comes back per its frequency. The dismissal time is kept
// per device in localStorage `baby-terminal-banner-<id>` (spec §4.1): the
// terminal holds no baby data (C3), so nothing is stored server-side.
import * as store from "./store.js";
import { locale } from "./i18n.js";

const KEY = (id) => `baby-terminal-banner-${id}`;

const STYLE = {
  reminder: "border border-(--color-border) bg-(--color-surface-2) text-(--color-text)",
  info: "border border-(--color-accent-emphasis) bg-(--color-accent)/10 text-(--color-accent-emphasis)",
  warning: "border border-(--color-danger-border) bg-(--color-danger-bg) text-(--color-danger-text)",
};

function dismissedAt(id) {
  try {
    return Number(localStorage.getItem(KEY(id))) || 0;
  } catch {
    return 0; // storage unavailable: keep showing the banner
  }
}

/** Most recent "HH:MM" local time at or before `now`. */
function lastOccurrence(at, now) {
  const [h, m] = at.split(":").map(Number);
  const d = new Date(now);
  d.setHours(h, m, 0, 0);
  if (d > now) d.setDate(d.getDate() - 1);
  return d.getTime();
}

function isDue(b, now) {
  const done = dismissedAt(b.id);
  if (!done) return true;
  switch (b.frequency.mode) {
    case "once":
      return false;
    case "daily":
      return done < lastOccurrence(b.frequency.at, now);
    case "interval":
      return now.getTime() - done >= b.frequency.everySeconds * 1000;
    default:
      return false;
  }
}

/** Banners to show right now, in config order. */
export function dueBanners(now = new Date()) {
  const all = store.getSession()?.banners || [];
  return all.filter((b) => isDue(b, now));
}

/** Changes exactly when the set of visible banners changes (for re-render). */
export function signature() {
  return dueBanners().map((b) => b.id).join(",");
}

export function dismiss(id) {
  try {
    localStorage.setItem(KEY(id), String(Date.now()));
  } catch {
    // storage unavailable: the banner just comes back on the next render
  }
}

function text(b) {
  const m = b.message || {};
  return m[locale()] || m.ru || m.en || m.be || "";
}

const esc = (s) => s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);

/** HTML for the due banners; each is a button with data-banner="<id>". */
export function html() {
  return dueBanners()
    .map(
      (b) => `<button type="button" data-banner="${esc(b.id)}"
              class="flex items-center gap-3 rounded-2xl px-4 py-3 text-left ${STYLE[b.type] || STYLE.reminder}">
        ${b.icon ? `<span class="text-2xl" aria-hidden="true">${esc(b.icon)}</span>` : ""}
        <span class="min-w-0 flex-1 text-base font-medium leading-tight">${esc(text(b))}</span>
      </button>`,
    )
    .join("");
}
