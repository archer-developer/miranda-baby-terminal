// In-app confirmation dialog (never window.confirm, spec §8). Mounts in
// #dialog-root above sheets; resolves true/false.
import { t } from "./i18n.js";

export function confirmDialog({ title, message, confirmLabel, cancelLabel, danger = false }) {
  return new Promise((resolve) => {
    const root = document.getElementById("dialog-root");
    const wrap = document.createElement("div");
    wrap.className = "fixed inset-0 z-[60] flex items-center justify-center bg-black/40 p-6 animate-fade-in";
    wrap.innerHTML = `
      <div role="dialog" aria-modal="true" class="w-full max-w-sm rounded-2xl border border-(--color-border) bg-(--color-surface) p-6 shadow-2xl animate-scale-in">
        <h2 class="dialog-title text-base font-semibold text-(--color-text)"></h2>
        <p class="dialog-message mt-2 text-sm text-(--color-text-muted)"></p>
        <div class="mt-5 flex justify-end gap-2">
          <button type="button" class="cancel-btn rounded-lg border border-(--color-border-strong) px-4 py-2.5 text-sm font-medium text-(--color-text) transition-colors hover:bg-(--color-surface-2)"></button>
          <button type="button" class="confirm-btn rounded-lg px-4 py-2.5 text-sm font-medium text-(--color-on-accent) transition-colors"></button>
        </div>
      </div>`;
    wrap.querySelector(".dialog-title").textContent = title || t("confirm_title");
    wrap.querySelector(".dialog-message").textContent = message || "";
    const cancel = wrap.querySelector(".cancel-btn");
    const confirm = wrap.querySelector(".confirm-btn");
    cancel.textContent = cancelLabel || t("cancel_button");
    confirm.textContent = confirmLabel || t("confirm_button");
    confirm.className += danger
      ? " bg-(--color-danger-icon) hover:opacity-90"
      : " bg-(--color-accent) hover:bg-(--color-accent-hover)";

    const done = (value) => {
      document.removeEventListener("keydown", onKey);
      wrap.remove();
      resolve(value);
    };
    const onKey = (e) => {
      if (e.key === "Escape") done(false);
    };
    cancel.addEventListener("click", () => done(false));
    confirm.addEventListener("click", () => done(true));
    wrap.addEventListener("click", (e) => {
      if (e.target === wrap) done(false);
    });
    document.addEventListener("keydown", onKey);
    root.appendChild(wrap);
    cancel.focus();
  });
}
