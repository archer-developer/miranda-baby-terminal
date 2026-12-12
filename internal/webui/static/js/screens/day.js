// Day screen (P4, §7.3) — TODO(next increment): summary cards, the 24-hour
// strip and the entry list with detail sheets. Until then an honest empty
// state; the tab and route already work.
import { t } from "../i18n.js";

export function mount(el) {
  el.innerHTML = `
    <div class="flex h-full flex-col items-center justify-center gap-3 p-8 text-center">
      <span class="text-5xl" aria-hidden="true">🌤️</span>
      <h2 class="text-lg font-semibold text-(--color-text)">${t("tab_day")}</h2>
      <p class="text-sm text-(--color-text-muted)">${t("screen_in_progress")}</p>
    </div>`;
}

export function unmount() {}
