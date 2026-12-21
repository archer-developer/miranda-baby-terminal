// Bottom sheets (§7.1, §8): mount outside the router container, above the
// tab bar with their own safe-area padding; the browser Back button closes
// an open sheet before it navigates; a child switch closes open sheets
// (after confirmation if values were entered, §5.5). One sheet at a time.
import { icon } from "./icons.js";
import { t } from "./i18n.js";
import * as store from "./store.js";
import { confirmDialog } from "./dialog.js";

let current = null; // {wrap, child, dirty, onClose, pushed}

export function isOpen() {
  return current !== null;
}

export function isDirty() {
  return current?.dirty || false;
}

export function openSheet({ title, build, onClose }) {
  closeSheet(true); // one at a time; no confirmation for programmatic replace

  const child = store.currentChild();
  const multi = store.children().length > 1;
  const wrap = document.createElement("div");
  wrap.innerHTML = `
    <div class="sheet-backdrop"></div>
    <div class="sheet-panel" role="dialog" aria-modal="true">
      <div class="sticky top-0 z-10 flex items-center justify-between gap-3 border-b border-(--color-border) bg-(--color-surface) px-5 py-4">
        <div class="min-w-0">
          <h2 class="sheet-title truncate text-base font-semibold text-(--color-text)"></h2>
          ${multi ? '<p class="sheet-child truncate text-xs text-(--color-text-faint)"></p>' : ""}
        </div>
        <button type="button" class="sheet-close inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-lg text-(--color-text-muted) transition-colors hover:bg-(--color-surface-2)" aria-label="${t("close_button")}">
          ${icon("close", "h-5 w-5")}
        </button>
      </div>
      <div class="sheet-body px-5 py-4"></div>
    </div>`;
  wrap.querySelector(".sheet-title").textContent = title;
  if (multi) wrap.querySelector(".sheet-child").textContent = child?.displayName || "";

  const entry = { wrap, child: child?.id || "", dirty: false, onClose, pushed: false };
  current = entry;

  const requestClose = async () => {
    if (entry.dirty) {
      const ok = await confirmDialog({
        title: t("sheet_discard_title"),
        message: t("sheet_discard_message"),
        confirmLabel: t("sheet_discard_confirm"),
        danger: true,
      });
      if (!ok) return;
    }
    closeSheet();
  };

  wrap.querySelector(".sheet-backdrop").addEventListener("click", requestClose);
  wrap.querySelector(".sheet-close").addEventListener("click", requestClose);

  // Back closes the sheet before it navigates: push a same-URL state; the
  // popstate handler below consumes it while a sheet is open.
  history.pushState({ babySheet: true }, "");
  entry.pushed = true;

  document.getElementById("sheet-root").appendChild(wrap);
  const body = wrap.querySelector(".sheet-body");
  build(body, {
    close: () => closeSheet(),
    markDirty: () => {
      entry.dirty = true;
    },
    child: entry.child,
  });
  // Only text fields take initial focus. Focusing the first button (a choice
  // tile) drew a focus ring around it on touch, a second frame next to the
  // selected state; the panel itself holds focus for screen readers instead.
  const first = body.querySelector("input, select, textarea");
  if (first) {
    first.focus({ preventScroll: true });
  } else {
    const panel = wrap.querySelector(".sheet-panel");
    panel.tabIndex = -1;
    panel.style.outline = "none";
    panel.focus({ preventScroll: true });
  }
  return entry;
}

/** closeSheet(immediate) — removes the panel; pops the history state we
 *  pushed so Back keeps working normally afterwards. */
export function closeSheet(immediate = false) {
  if (!current) return;
  const entry = current;
  current = null;
  const remove = () => {
    entry.wrap.remove();
    if (entry.onClose) entry.onClose();
  };
  if (immediate) {
    remove();
  } else {
    entry.wrap.classList.add("sheet-closing");
    setTimeout(remove, 200);
  }
  if (entry.pushed && history.state?.babySheet) history.back();
}

window.addEventListener("popstate", () => {
  if (current) closeSheet(true);
});
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && current) closeSheet();
});

// Child switch closes open sheets (§5.5). The caller (Settings) confirms
// discarding entered values BEFORE switching; here the close is final.
store.on("child", () => closeSheet(true));
