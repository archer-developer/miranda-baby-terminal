// SPA entrypoint: session bootstrap, header, banners, refresh triggers
// (§5.7), the re-login overlay (S-56) and the hash router with the
// screens. Native ES modules, no bundler (S-61).
import "./pwa.js";
import * as api from "./api.js";
import * as store from "./store.js";
import * as router from "./router.js";
import * as theme from "./theme.js";
import * as clientlog from "./clientlog.js";
import * as realtime from "./realtime.js";
import * as push from "./push.js";
import * as sheet from "./sheet.js";
import * as undo from "./undo.js";
import { showToast } from "./toast.js";
import { confirmDialog } from "./dialog.js";
import { t, fmtAge } from "./i18n.js";
import { isSupported, loginWithPasskey, loginWithPassword } from "./webauthn.js";
import * as main from "./screens/main.js";
import * as day from "./screens/day.js";
import * as card from "./screens/card.js";
import * as album from "./screens/album.js";
import * as settings from "./screens/settings.js";

const SCREEN_OF_HASH = { "#/": "state", "#/day": "days", "#/card": "medcard", "#/album": "album" };
const SCREEN_NAME = { "#/": "main", "#/day": "day", "#/card": "card", "#/album": "album", "#/settings": "settings" };

let offline = !navigator.onLine;
let upstreamDown = false;
let booted = false;

// --- banners (§7.5 precedence: offline wins over upstream) ---

function syncBanners() {
  const off = document.getElementById("banner-offline");
  const up = document.getElementById("banner-upstream");
  off.hidden = !offline;
  up.hidden = offline || !upstreamDown;
  store.emit("offline", offline);
}

window.addEventListener("offline", () => {
  offline = true;
  syncBanners();
});
window.addEventListener("online", () => {
  offline = false;
  syncBanners();
  refreshCurrent();
});
window.addEventListener("baby:upstream", (e) => {
  upstreamDown = !!e.detail?.down;
  document.getElementById("banner-upstream-text").textContent =
    e.detail?.code === "AUTH_UNAVAILABLE" ? t("banner_auth") : t("banner_upstream");
  syncBanners();
});
document.getElementById("banner-retry").addEventListener("click", refreshCurrent);

export function isOffline() {
  return offline;
}

// --- header ---

function syncHeader() {
  const child = store.currentChild();
  const nameEl = document.getElementById("header-child-name");
  const ageEl = document.getElementById("header-child-age");
  const chevron = document.getElementById("header-child-chevron");
  nameEl.textContent = child?.displayName || t("app_name");
  ageEl.textContent = child ? fmtAge(child.birthDate) : "";
  const multi = store.children().length > 1;
  chevron.classList.toggle("hidden", !multi);
}

document.getElementById("header-child").addEventListener("click", () => {
  if (store.children().length > 1) location.hash = "#/settings";
});

const refreshBtn = document.getElementById("refresh-btn");
refreshBtn.addEventListener("click", () => {
  clientlog.log("refresh");
  refreshCurrent();
});

async function refreshCurrent() {
  const screen = SCREEN_OF_HASH[router.currentHash()];
  if (!screen || !store.getSession()) return;
  const icon = document.getElementById("refresh-icon");
  icon.classList.add("animate-spin-slow");
  refreshBtn.disabled = true;
  try {
    await store.refresh(screen);
  } catch {
    /* banners + toasts already carry the failure */
  } finally {
    icon.classList.remove("animate-spin-slow");
    refreshBtn.disabled = false;
  }
}

// --- live-connection indicator (design-system StatusPill, like Miranda's
// nav dot): success dot when live, faint pulsing dot while (re)connecting;
// phones show the dot only, so title/aria-label carry the localized state. ---

let wsConnected = false;

function syncWsIndicator() {
  const dot = document.getElementById("ws-dot");
  const pill = document.getElementById("ws-status-pill");
  const label = document.getElementById("ws-status");
  if (!dot || !pill || !label) return;
  dot.className = `h-2 w-2 shrink-0 rounded-full ${wsConnected ? "bg-(--color-success-dot)" : "bg-(--color-text-faint) animate-pulse-soft"}`;
  const text = wsConnected ? t("ws_connected") : t("ws_disconnected");
  label.textContent = text;
  pill.title = text;
  pill.setAttribute("aria-label", text);
}

store.on("ws", (connected) => {
  wsConnected = !!connected;
  syncWsIndicator();
});

// --- read-only mode (S-50) ---

window.addEventListener("baby:readonly", (e) => {
  store.markReadOnly(e.detail);
  showToast(t("readonly_toast"), { type: "info" });
});

// --- session expiry & re-login overlay (S-56) ---

window.addEventListener("baby:unauthorized", () => {
  if (!booted) {
    location.href = "/login?expired=1";
    return;
  }
  showReLogin();
});

let reLoginOpen = false;

function showReLogin() {
  if (reLoginOpen) return;
  reLoginOpen = true;
  const wrap = document.createElement("div");
  wrap.className = "fixed inset-0 z-[70] flex items-center justify-center bg-(--color-bg)/95 p-6 backdrop-blur";
  wrap.innerHTML = `
    <div class="w-full max-w-sm rounded-2xl border border-(--color-border) bg-(--color-surface) p-6 shadow-2xl">
      <h2 class="text-base font-semibold text-(--color-text)">${t("relogin_title")}</h2>
      <p class="mt-1 text-sm text-(--color-text-muted)">${t("relogin_message")}</p>
      <div class="relogin-error mt-3 hidden rounded-lg border border-(--color-danger-border) bg-(--color-danger-bg) px-3 py-2 text-sm text-(--color-danger-text)"></div>
      <form class="relogin-form mt-4 space-y-3">
        <input name="username" type="text" autocomplete="username" placeholder="${t("login_username_label")}"
               class="w-full rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3.5 py-2.5 text-sm" />
        <input name="password" type="password" autocomplete="current-password" placeholder="${t("login_password_label")}"
               class="w-full rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3.5 py-2.5 text-sm" />
        <button type="submit" class="w-full rounded-xl bg-(--color-accent) px-3.5 py-2.5 text-sm font-medium text-(--color-on-accent)">${t("login_button")}</button>
      </form>
      ${isSupported() ? `<button type="button" class="relogin-biometric mt-3 w-full rounded-xl border border-(--color-border-strong) px-3.5 py-2.5 text-sm font-medium text-(--color-text)">${t("login_biometric_button")}</button>` : ""}
    </div>`;
  document.body.appendChild(wrap);

  const errEl = wrap.querySelector(".relogin-error");
  const fail = (msg) => {
    errEl.textContent = msg;
    errEl.classList.remove("hidden");
  };

  const succeed = async () => {
    const sess = await api.get("/api/session");
    const sameUser = sess?.user?.username === store.getSession()?.user?.username;
    wrap.remove();
    reLoginOpen = false;
    if (!sameUser) {
      // A different user: discard sheets and the previous user's store,
      // and reopen the live stream under the new session.
      sheet.closeSheet(true);
      undo.clearUndo();
      store.clear();
      realtime.stop();
    }
    store.setSession(sess);
    syncHeader();
    if (!sameUser) {
      location.hash = "#/";
    }
    refreshCurrent();
    realtime.start();
    push.sync();
  };

  wrap.querySelector(".relogin-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const f = e.target;
    try {
      await loginWithPassword(f.username.value.trim(), f.password.value);
      await succeed();
    } catch (err) {
      fail(err?.code === "RATE_LIMITED" ? t("login_rate_limited", Math.max(1, Math.ceil((err.retryAfter || 0) / 60))) : t("login_error"));
    }
  });
  wrap.querySelector(".relogin-biometric")?.addEventListener("click", async () => {
    try {
      await loginWithPasskey();
      await succeed();
    } catch {
      fail(t("login_biometric_error"));
    }
  });
}

// --- no access to any child (§5.1) ---

function renderNoAccess() {
  const app = document.getElementById("app");
  app.innerHTML = `
    <div class="flex h-full flex-col items-center justify-center gap-4 p-8 text-center">
      <span class="text-5xl" aria-hidden="true">🌙</span>
      <h2 class="text-lg font-semibold text-(--color-text)">${t("no_access_title")}</h2>
      <button type="button" class="no-access-logout rounded-xl border border-(--color-border-strong) px-4 py-2.5 text-sm font-medium text-(--color-text)">${t("logout_button")}</button>
    </div>`;
  app.querySelector(".no-access-logout").addEventListener("click", logout);
}

export async function logout() {
  clientlog.log("logout");
  realtime.stop();
  try {
    // While the session is still valid: stop this device's notifications
    // for the signing-out user (a shared device must not keep them).
    await push.disable();
  } catch {
    /* best effort — a stale registration only costs a harmless push */
  }
  try {
    await api.post("/api/auth/logout", {});
  } catch {
    /* the cookie is cleared server-side on success; a failed logout still
       leaves the app — the next session check will bounce to /login */
  }
  undo.clearUndo();
  store.clear();
  location.href = "/login";
}

window.addEventListener("baby:logout", logout);

// --- refresh triggers (§5.7) ---

let visibilityTimer = null;
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState !== "visible") return;
  clearTimeout(visibilityTimer);
  visibilityTimer = setTimeout(refreshCurrent, 1000); // debounced 1 s
});

// Midnight rollover (§5.4): re-request days when the child-local date
// changes while the screen is visible.
let lastLocalDate = "";
function childLocalDate() {
  const child = store.currentChild();
  if (!child) return "";
  return new Intl.DateTimeFormat("en-CA", { timeZone: child.timezone, year: "numeric", month: "2-digit", day: "2-digit" }).format(new Date());
}
setInterval(() => {
  if (document.visibilityState !== "visible") return;
  const today = childLocalDate();
  if (lastLocalDate && today !== lastLocalDate) {
    store.refresh("days").catch(() => {});
    store.refresh("state").catch(() => {});
  }
  lastLocalDate = today;
}, 30000);

// --- boot ---

theme.init(document.getElementById("theme-toggle"));

router.register("#/", main);
router.register("#/day", day);
router.register("#/card", card);
router.register("#/album", album);
router.register("#/settings", settings);
router.setDefault("#/");
router.onChange((hash) => {
  clientlog.setScreen(SCREEN_NAME[hash] || "main");
  clientlog.log("screen_open", { hash });
  refreshCurrent();
  syncHeader();
});

store.on("session", syncHeader);
store.on("child", () => {
  syncHeader();
  refreshCurrent();
});
store.on("no-access", () => renderNoAccess());

// A language change swaps every client-rendered string at once (S-67);
// the shell's own template strings carry data-i18n for the same pass.
window.addEventListener("baby:lang", () => {
  for (const el of document.querySelectorAll("[data-i18n]")) {
    el.textContent = t(el.dataset.i18n);
  }
  syncHeader();
  syncWsIndicator(); // title/aria-label are not covered by the data-i18n pass
});

async function boot() {
  let sess;
  try {
    sess = await api.get("/api/session");
  } catch {
    return; // 401 already redirected; 502 shows the banner after boot
  }
  booted = true;
  store.setSession(sess);
  syncHeader();
  syncBanners();
  lastLocalDate = childLocalDate();
  if (store.children().length === 0) {
    renderNoAccess();
    return;
  }
  router.start();
  realtime.start();
  push.sync();
}

boot();
