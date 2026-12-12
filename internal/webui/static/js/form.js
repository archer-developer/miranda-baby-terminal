// Shared form primitives for the sheets: steppers with clamping warnings
// (§5.2 limits) and the datetime-local helpers ("Изменить время", at most
// +1 h into the future, dates across midnight allowed).

export function stepperRow(name, label, min, max, step, value) {
  return `
    <div data-step="${name}">
      <p class="mb-1.5 text-sm font-medium text-(--color-text-muted)">${label}</p>
      <div class="flex items-center gap-2">
        <button type="button" data-dec class="inline-flex h-12 w-12 shrink-0 items-center justify-center rounded-xl border border-(--color-border) text-(--color-text) transition-colors hover:bg-(--color-surface-2)" aria-label="−">−</button>
        <input type="number" min="${min}" max="${max}" step="${step}" value="${value}" inputmode="numeric"
               class="w-full rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3 py-2.5 text-center text-lg font-semibold tabular-nums" />
        <button type="button" data-inc class="inline-flex h-12 w-12 shrink-0 items-center justify-center rounded-xl border border-(--color-border) text-(--color-text) transition-colors hover:bg-(--color-surface-2)" aria-label="+">+</button>
      </div>
    </div>`;
}

export function wireSteppers(root, onClamp) {
  for (const row of root.querySelectorAll("[data-step]")) {
    const input = row.querySelector("input");
    const min = Number(input.min);
    const max = Number(input.max);
    const step = Number(input.step) || 1;
    const clampWarn = () => {
      let v = Number(input.value);
      if (Number.isNaN(v)) return;
      if (v < min || v > max) {
        if (onClamp) onClamp(min, max);
        v = Math.min(max, Math.max(min, v));
      }
      input.value = String(v);
    };
    row.querySelector("[data-dec]").addEventListener("click", () => {
      input.value = String(Math.max(min, (Number(input.value) || 0) - step));
    });
    row.querySelector("[data-inc]").addEventListener("click", () => {
      input.value = String(Math.min(max, (Number(input.value) || 0) + step));
    });
    input.addEventListener("change", clampWarn);
  }
}

export function toLocalInput(d) {
  const pad = (n) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** Escape a stored string for safe interpolation into innerHTML — medical
 *  content and notes are shown exactly as stored, never as markup. */
export function esc(s) {
  return String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
}
