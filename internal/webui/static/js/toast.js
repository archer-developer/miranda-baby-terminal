// Toasts above the tab bar (§7.1). One undo toast at a time — a new action
// replaces it and the previous action can no longer be undone (§5.9).
import { icon } from "./icons.js";
import { t } from "./i18n.js";

const AUTO_DISMISS_MS = 4000;

function region() {
  return document.getElementById("toast-root");
}

/** showToast(message, {type, actionLabel, onAction, duration}) → dismiss fn.
 *  type: "success" | "error" | "info". Message is textContent, never HTML. */
export function showToast(message, { type = "info", actionLabel, onAction, duration = AUTO_DISMISS_MS } = {}) {
  const root = region();
  if (!root) return () => {};
  const accents = {
    success: "text-(--color-success-text)",
    error: "text-(--color-danger-icon)",
    info: "text-(--color-text-muted)",
  };

  const el = document.createElement("div");
  el.className =
    "animate-slide-up pointer-events-auto flex w-full max-w-sm items-center gap-3 rounded-xl border border-(--color-border) bg-(--color-surface)/95 p-4 shadow-lg shadow-black/10 backdrop-blur";
  el.innerHTML = `
    <span class="${accents[type] || accents.info} shrink-0">${icon(type === "error" ? "alert-circle" : "check", "h-5 w-5")}</span>
    <p class="message-text min-w-0 flex-1 text-sm leading-snug text-(--color-text)"></p>`;
  el.querySelector(".message-text").textContent = message;

  let timer = null;
  const dismiss = () => {
    if (timer) clearTimeout(timer);
    el.style.animation = "fade-in 160ms ease-out reverse both";
    el.addEventListener("animationend", () => el.remove(), { once: true });
    setTimeout(() => el.remove(), 400); // reduced-motion / no-animation fallback
  };

  if (actionLabel && onAction) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className =
      "shrink-0 rounded-lg border border-(--color-accent-emphasis) px-3 py-1.5 text-sm font-semibold text-(--color-accent-emphasis) transition-colors hover:bg-(--color-surface-2)";
    btn.textContent = actionLabel;
    btn.addEventListener("click", () => {
      btn.disabled = true;
      dismiss();
      onAction();
    });
    el.appendChild(btn);
  } else {
    const close = document.createElement("button");
    close.type = "button";
    close.setAttribute("aria-label", t("close_button"));
    close.className = "shrink-0 rounded-md p-1 text-(--color-text-faint) transition-colors hover:bg-(--color-surface-2) hover:text-(--color-text-muted)";
    close.innerHTML = icon("close", "h-4 w-4");
    close.addEventListener("click", dismiss);
    el.appendChild(close);
  }

  // Tap anywhere on the toast to dismiss it; the buttons keep their own
  // behaviour (the undo action must run its handler, not just close).
  el.addEventListener("click", (e) => {
    if (e.target.closest("button")) return;
    dismiss();
  });

  root.appendChild(el);
  timer = setTimeout(dismiss, duration);
  return dismiss;
}
