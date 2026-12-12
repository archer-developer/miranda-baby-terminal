// Medical card screen (P5, §5.6, §7.4) — TODO(next increment): collapsible
// sections with per-section errors and overdue highlighting. Until then an
// honest empty state; the tab and route already work.
import { t } from "../i18n.js";

export function mount(el) {
  el.innerHTML = `
    <div class="flex h-full flex-col items-center justify-center gap-3 p-8 text-center">
      <span class="text-5xl" aria-hidden="true">💗</span>
      <h2 class="text-lg font-semibold text-(--color-text)">${t("tab_card")}</h2>
      <p class="text-sm text-(--color-text-muted)">${t("screen_in_progress")}</p>
    </div>`;
}

export function unmount() {}
