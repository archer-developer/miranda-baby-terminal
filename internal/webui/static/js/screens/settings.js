// Settings (§7.8, S-66): child (several visible only), language, undo
// toggle, theme, account + logout. Not a tab — the bar stays with no tab
// active. A child switch confirms discarding a dirty sheet first (§5.5),
// then returns to the previous screen.
import * as store from "../store.js";
import * as router from "../router.js";
import * as sheet from "../sheet.js";
import { confirmDialog } from "../dialog.js";
import { t, setLanguage, fmtAge } from "../i18n.js";
import { applyTheme, currentTheme } from "../theme.js";
import { icon } from "../icons.js";
import * as clientlog from "../clientlog.js";
import * as push from "../push.js";
import { showToast } from "../toast.js";

let container = null;
let unsubs = [];

export function mount(el) {
  container = el;
  render();
  unsubs = [
    store.on("session", render),
    store.on("undo-pref", render),
  ];
  window.addEventListener("baby:lang", render);
  window.addEventListener("baby:theme", render);
}

export function unmount() {
  for (const u of unsubs) u();
  unsubs = [];
  window.removeEventListener("baby:lang", render);
  window.removeEventListener("baby:theme", render);
  container = null;
}

function row(title, inner) {
  return `
    <section class="rounded-2xl border border-(--color-border) bg-(--color-surface)/70 p-4">
      <h2 class="mb-3 text-sm font-semibold text-(--color-text)">${title}</h2>
      ${inner}
    </section>`;
}

function render() {
  if (!container) return;
  const sess = store.getSession();
  const children = store.children();
  const current = store.currentChild();
  const lang = document.documentElement.lang;
  const theme = currentTheme();
  const displayName = sess?.user?.full_name || sess?.user?.username || "";

  container.innerHTML = `
    <div class="mx-auto flex max-w-lg flex-col gap-3 p-4">
      <h1 class="px-1 text-lg font-semibold text-(--color-text)">${t("settings_title")}</h1>

      ${children.length > 1 ? row(t("settings_child"), `
        <div class="flex flex-col gap-1">
          ${children.map((c) => `
            <label class="flex min-h-12 cursor-pointer items-center gap-3 rounded-xl px-3 py-2 transition-colors hover:bg-(--color-surface-2)">
              <input type="radio" name="child" value="${c.id}" ${c.id === current?.id ? "checked" : ""} class="h-4 w-4 accent-(--color-accent)" />
              <span class="min-w-0 flex-1">
                <span class="block truncate text-sm font-medium text-(--color-text)">${c.displayName}</span>
                <span class="block text-xs text-(--color-text-faint)">${fmtAge(c.birthDate)}</span>
              </span>
            </label>`).join("")}
        </div>`) : children.length === 1 ? row(t("settings_child"), `
        <p class="text-sm text-(--color-text-muted)">${children[0].displayName} · ${fmtAge(children[0].birthDate)}</p>`) : ""}

      ${row(t("settings_language"), `
        <div class="flex flex-col gap-1">
          ${[["en", "English"], ["be", "Беларуская"], ["ru", "Русский"]].map(([code, label]) => `
            <label class="flex min-h-12 cursor-pointer items-center gap-3 rounded-xl px-3 py-2 transition-colors hover:bg-(--color-surface-2)">
              <input type="radio" name="lang" value="${code}" ${code === lang ? "checked" : ""} class="h-4 w-4 accent-(--color-accent)" />
              <span class="text-sm font-medium text-(--color-text)">${label}</span>
            </label>`).join("")}
        </div>`)}

      ${row(t("settings_undo"), `
        <label class="flex cursor-pointer items-center justify-between gap-3">
          <span class="text-sm text-(--color-text-muted)">${t("settings_undo_hint")}</span>
          <input type="checkbox" name="undo" ${store.undoEnabled() ? "checked" : ""} class="h-5 w-5 accent-(--color-accent)" />
        </label>`)}

      ${row(t("settings_push"), `
        <p class="mb-3 text-sm text-(--color-text-muted)">${t("settings_push_hint")}</p>
        <div class="push-row" aria-live="polite"></div>`)}

      ${row(t("settings_theme"), `
        <div class="grid grid-cols-2 gap-2">
          ${[["light", t("theme_light")], ["dark", t("theme_dark")]].map(([v, label]) => `
            <button type="button" data-theme="${v}" class="min-h-12 rounded-xl border px-3 py-2.5 text-sm font-medium transition-colors ${v === theme ? "border-(--color-accent-emphasis) bg-(--color-accent)/10 text-(--color-accent-emphasis)" : "border-(--color-border) text-(--color-text) hover:bg-(--color-surface-2)"}">${label}</button>`).join("")}
        </div>`)}

      ${row(t("settings_account"), `
        <div class="flex items-center justify-between gap-3">
          <span class="truncate text-sm font-medium text-(--color-text)">${displayName}</span>
          <button type="button" class="logout-btn rounded-xl border border-(--color-danger-border) px-4 py-2.5 text-sm font-medium text-(--color-danger-text) transition-colors hover:bg-(--color-danger-bg)">${t("logout_button")}</button>
        </div>`)}

      ${row(t("settings_app"), `
        <div class="flex items-center justify-between gap-3">
          <span class="text-sm text-(--color-text-muted)">${t("settings_version")}</span>
          <span class="font-mono text-xs text-(--color-text-faint)">${window.BABY_VERSION || "—"}</span>
        </div>
        <button type="button" class="refresh-app-btn mt-3 flex w-full items-center justify-center gap-2 rounded-xl border border-(--color-border) px-4 py-2.5 text-sm font-medium text-(--color-text-muted) transition-colors hover:border-(--color-border-strong) hover:bg-(--color-surface-2)">
          ${icon("refresh", "h-4 w-4")}${t("settings_refresh_button")}
        </button>`)}
    </div>`;

  for (const radio of container.querySelectorAll('[name="child"]')) {
    radio.addEventListener("change", async () => {
      if (sheet.isDirty()) {
        const ok = await confirmDialog({
          title: t("sheet_discard_title"),
          message: t("sheet_discard_message"),
          confirmLabel: t("sheet_discard_confirm"),
          danger: true,
        });
        if (!ok) {
          render();
          return;
        }
      }
      clientlog.log("child_switch", { child: radio.value });
      store.selectChild(radio.value);
      location.hash = router.previousHash() || "#/";
    });
  }

  for (const radio of container.querySelectorAll('[name="lang"]')) {
    radio.addEventListener("change", async () => {
      clientlog.log("language_change", { lang: radio.value });
      await setLanguage(radio.value);
      push.sync(); // the notification text follows the UI language
    });
  }

  container.querySelector('[name="undo"]').addEventListener("change", (e) => {
    clientlog.log("undo_toggle", { on: e.target.checked });
    store.setUndo(e.target.checked);
  });

  for (const btn of container.querySelectorAll("[data-theme]")) {
    btn.addEventListener("click", () => {
      clientlog.log("theme_change", { theme: btn.dataset.theme });
      applyTheme(btn.dataset.theme);
    });
  }

  renderPushRow();

  container.querySelector(".logout-btn").addEventListener("click", () => {
    window.dispatchEvent(new CustomEvent("baby:logout"));
  });

  // Installed PWAs have no browser reload button and can resume a stale
  // shell (Miranda's profile.js force-refresh). location.reload() is
  // guaranteed fresh: the shell is served no-store and sw.js caches nothing.
  container.querySelector(".refresh-app-btn").addEventListener("click", () => {
    clientlog.log("app_refresh", { version: window.BABY_VERSION || "" });
    location.reload();
  });
}

// The notification row fills in asynchronously: whether push can work here
// depends on the browser, the permission and the server, none of which the
// synchronous render knows. A stale answer for a closed screen is dropped.
async function renderPushRow() {
  const el = container?.querySelector(".push-row");
  if (!el) return;
  const { state } = await push.status();
  if (!container || container.querySelector(".push-row") !== el) return;

  const blocked = {
    unsupported: "settings_push_unsupported",
    denied: "settings_push_denied",
    unavailable: "settings_push_unavailable",
  }[state];
  if (blocked) {
    el.innerHTML = `<p class="text-sm text-(--color-text-faint)">${t(blocked)}</p>`;
    return;
  }

  el.innerHTML = `
    <label class="flex cursor-pointer items-center justify-between gap-3">
      <span class="text-sm font-medium text-(--color-text)">${t("settings_push_enable")}</span>
      <input type="checkbox" name="push" ${state === "on" ? "checked" : ""} class="h-5 w-5 accent-(--color-accent)" />
    </label>`;
  const box = el.querySelector('[name="push"]');
  box.addEventListener("change", async () => {
    const want = box.checked;
    box.disabled = true;
    clientlog.log("push_toggle", { on: want });
    try {
      if (want) await push.enable();
      else await push.disable();
    } catch {
      showToast(t("settings_push_error"), { type: "error" });
    }
    renderPushRow(); // reflect what actually happened (permission may be denied)
  });
}
