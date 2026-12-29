// Day screen (P4, §7.3): "Сегодня" and "Вчера" as visually separate blocks,
// each with summary cards (Еда / Сон / Прогулка / Подгузники), a 24-hour strip (bars
// for processes in the main lane: sleep, timed feedings and walks, with a
// walk/sleep or walk/feeding overlap striped in the two event colors;
// dots for facts: instant feedings and diapers; now-line today) and the
// chronological entry list. Tapping an entry opens a detail sheet with
// "Удалить" and, for an unfinished timed feeding, "Указать окончание"
// (§4.4). No swipe or long-press gestures.
import * as api from "../api.js";
import * as store from "../store.js";
import * as sheet from "../sheet.js";
import * as undo from "../undo.js";
import { doWrite, afterWrite } from "../write.js";
import { stepperRow, wireSteppers, toLocalInput, esc } from "../form.js";
import { showToast } from "../toast.js";
import { confirmDialog } from "../dialog.js";
import { t, fmtTime, fmtDateTime, fmtMinutes, fmtDate } from "../i18n.js";
import * as clientlog from "../clientlog.js";
const KIND_EMOJI = { feeding: "🍼", diaper: "🧷", sleep: "😴", walk: "👟" };
// Event colors come only from the --color-feed/sleep/walk/diaper tokens
// (input.css); the classes below must stay literal for Tailwind's scanner.
const KIND_CHIP = {
  feeding: "bg-(--color-feed)/15",
  diaper: "bg-(--color-diaper)/15",
  sleep: "bg-(--color-sleep)/15",
  walk: "bg-(--color-walk)/15",
};
const TIMED_TYPES = new Set(["breast", "expressed_milk", "formula"]);

let container = null;
let days = null;
let unsubs = [];

export function mount(el) {
  container = el;
  days = store.get("days") || null;
  render();
  unsubs = [
    store.on("update:days", (d) => {
      days = d;
      render();
    }),
    store.on("child", () => {
      days = store.get("days") || null;
      render();
    }),
    store.on("readonly", render),
  ];
  window.addEventListener("baby:lang", render);
}

export function unmount() {
  for (const u of unsubs) u();
  unsubs = [];
  window.removeEventListener("baby:lang", render);
  container = null;
}

// --- child-local time helpers (the strip positions events in the child's
// timezone, S-31) ---

function tz() {
  return store.currentChild()?.timezone || undefined;
}

function localDate(iso) {
  return new Intl.DateTimeFormat("en-CA", { timeZone: tz(), year: "numeric", month: "2-digit", day: "2-digit" }).format(new Date(iso));
}

function localMinutes(iso) {
  const parts = new Intl.DateTimeFormat("en-GB", { timeZone: tz(), hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).formatToParts(new Date(iso));
  const h = Number(parts.find((p) => p.type === "hour").value);
  const m = Number(parts.find((p) => p.type === "minute").value);
  return h * 60 + m;
}

// --- render ---

function render() {
  if (!container) return;
  if (!days) {
    container.innerHTML = `
      <div class="flex flex-col gap-4 p-4">
        <div class="skeleton h-40 animate-shimmer"></div>
        <div class="skeleton h-40 animate-shimmer"></div>
      </div>`;
    return;
  }
  const todayISO = localDate(new Date().toISOString());
  const custom = store.getDaysDate() !== "";
  container.innerHTML = `
    <div class="mx-auto flex max-w-2xl flex-col gap-6 p-4">
      ${datePicker(todayISO)}
      ${dayBlock(days.today, days.today.date === todayISO, days.yesterday, true, custom)}
      ${dayBlock(days.yesterday, false, days.today, false, custom)}
    </div>`;
  for (const btn of container.querySelectorAll("[data-entry]")) {
    btn.addEventListener("click", () => {
      const [which, id] = [btn.dataset.day, btn.dataset.entry];
      const entry = days[which].entries.find((e) => e.id === id);
      if (entry) openDetailSheet(entry);
    });
  }
  const dateInput = container.querySelector('input[type="date"]');
  dateInput?.addEventListener("change", () => pickDate(dateInput.value));
  container.querySelector(".reset-date")?.addEventListener("click", () => pickDate(""));
}

// Date picker (owner decision 2026-12-13): any pair of days, not only
// today/yesterday. The picked date is the newer day of the pair; the
// second block is always the day before it. "" restores the default.
function datePicker(todayISO) {
  const selected = store.getDaysDate() || todayISO;
  return `
    <div class="flex items-center gap-2">
      <input type="date" value="${esc(selected)}" max="${esc(todayISO)}" aria-label="${t("day_date_label")}"
        class="min-h-11 min-w-0 flex-1 rounded-xl border border-(--color-border-strong) bg-(--color-surface)/70 px-3.5 py-2 text-sm text-(--color-text)" />
      ${store.getDaysDate() ? `<button type="button" class="reset-date min-h-11 shrink-0 rounded-xl bg-(--color-accent) px-4 py-2 text-sm font-semibold text-(--color-on-accent) transition-opacity hover:opacity-90">${t("day_today")}</button>` : ""}
    </div>`;
}

function pickDate(date) {
  clientlog.log("day_date_pick", { date: date || "today" });
  store.setDaysDate(date);
  // Stale-while-revalidate (§5.7): the previous pair stays visible under
  // the progress bar until the new one arrives; on error it is kept.
  store.refresh("days").catch((err) => {
    showToast(t("card_error", err.code || "UNKNOWN"), { type: "error" });
  });
}

// isNewer marks the top block of the pair (the only one a carried sleep
// tail can land in); isToday is the actual today (now-line, open-sleep end).
function dayBlock(day, isToday, otherDay, isNewer, custom) {
  const header = custom ? fmtDate(day.date + "T00:00:00") : isToday ? t("day_today") : t("day_yesterday");
  return `
    <section class="${isToday ? "" : "opacity-90"}">
      <div class="mb-2 flex items-center justify-between gap-2 px-1">
        <h2 class="${isToday ? "text-lg font-semibold text-(--color-text)" : "text-base font-medium text-(--color-text-muted)"}">${header}</h2>
        ${custom ? "" : `<span class="text-xs text-(--color-text-faint)">${esc(day.date)}</span>`}
      </div>
      ${day.incomplete ? `<div class="mb-2 rounded-lg bg-(--color-warning-bg)/10 px-3 py-1.5 text-xs font-medium text-(--color-warning-text)">${t("day_incomplete")}</div>` : ""}
      <div class="grid grid-cols-2 gap-2">
        ${foodCard(day)}
        ${sleepCard(day)}
        ${walkCard(day)}
        ${diaperCard(day)}
      </div>
      ${strip(day, isToday, otherDay, isNewer)}
      ${entryList(day, isToday)}
    </section>`;
}

function card(title, big, lines) {
  return `
    <div class="rounded-xl border border-(--color-border) bg-(--color-surface)/70 p-3">
      <p class="text-xs font-medium text-(--color-text-muted)">${title}</p>
      <p class="mt-1 text-lg font-semibold leading-tight text-(--color-text)">${big}</p>
      <div class="mt-1 space-y-0.5 text-[11px] leading-snug text-(--color-text-faint)">${lines}</div>
    </div>`;
}

function foodCard(day) {
  const f = day.feedings;
  const lines = [];
  if (f.breastMinutes.left || f.breastMinutes.right) {
    lines.push(`<p>${t("feeding.type.breast")}: ${t("summary.breastBoth", f.breastMinutes.left, f.breastMinutes.right)}</p>`);
  }
  for (const type of ["expressed_milk", "formula", "water"]) {
    if (f.ml[type] > 0) lines.push(`<p>${t("feeding.type." + type)}: ${t("unit.ml", f.ml[type])}</p>`);
  }
  if (f.solidsGrams > 0) lines.push(`<p>${t("feeding.type.solids")}: ${t("unit.g", f.solidsGrams)}</p>`);
  return card(t("day_food"), String(f.count), lines.join(""));
}

function sleepCard(day) {
  const s = day.sleep;
  const lines = [];
  if (s.napMinutes > 0) lines.push(`<p>${t("day_sleep_nap", fmtMinutes(s.napMinutes))}</p>`);
  if (s.nightMinutes > 0) lines.push(`<p>${t("day_sleep_night", fmtMinutes(s.nightMinutes))}</p>`);
  if (s.count > 0) lines.push(`<p>${t("day_sleep_count", s.count)}</p>`);
  if (s.open) lines.push(`<p class="font-medium text-(--color-sleep-text)">${t("day_sleep_open", fmtMinutes(s.open.elapsedMinutes))}</p>`);
  lines.push(`<p>${t("day_awake", fmtMinutes(day.awakeMinutes))}</p>`);
  return card(t("day_sleep"), fmtMinutes(s.totalMinutes), lines.join(""));
}

function walkCard(day) {
  const w = day.walks;
  const lines = [];
  if (w.count > 0) lines.push(`<p>${t("day_walk_count", w.count)}</p>`);
  if (w.open) lines.push(`<p class="font-medium text-(--color-walk-text)">${t("day_walk_open", fmtMinutes(w.open.elapsedMinutes))}</p>`);
  return card(t("day_walk"), fmtMinutes(w.totalMinutes), lines.join(""));
}

function diaperCard(day) {
  const d = day.diapers;
  const lines = [];
  for (const type of ["wet", "dirty", "mixed", "dry"]) {
    if (d.byType[type] > 0) lines.push(`<p>${t("diaper.type." + type)}: ${d.byType[type]}</p>`);
  }
  return card(t("day_diapers"), String(d.count), lines.join(""));
}

// --- 24-hour strip ---

function sleepIntervals(day, isToday, otherDay, isNewer) {
  const intervals = [];
  const onDay = (iso) => localDate(iso) === day.date;
  for (const e of day.entries) {
    if (e.kind !== "sleep") continue;
    const start = onDay(e.startedAt) ? localMinutes(e.startedAt) : 0;
    let end;
    if (e.endedAt) end = onDay(e.endedAt) ? localMinutes(e.endedAt) : 1440;
    else end = isToday ? localMinutes(new Date().toISOString()) : 1440;
    intervals.push([start, Math.max(end, start + 3)]);
  }
  // The carried tail of a sleep that started the previous day: its minutes
  // belong to this day too (§5.4 overlap split), so the strip shows them.
  // Only the newer block of the pair may scan the other day's entries: a
  // sleep started on the newer day never overlaps the older one, and an
  // open nap there used to pass the crosses check (!endedAt) and paint a
  // full-width [0, 1440] bar over the whole older strip (found in
  // production 2026-12-13). An open tail runs to now on the actual today,
  // and to the day's end on a past pair.
  if (otherDay && isNewer) {
    for (const e of otherDay.entries) {
      if (e.kind !== "sleep" || onDay(e.startedAt)) continue;
      const crosses = !e.endedAt || onDay(e.endedAt);
      if (!crosses) continue;
      const end = e.endedAt ? localMinutes(e.endedAt) : isToday ? localMinutes(new Date().toISOString()) : 1440;
      if (end > 0) intervals.push([0, Math.max(end, 3)]);
    }
  }
  return intervals;
}

// Walks are processes like sleep: a bar from start to end, or to now / the
// day's end while open. A walk started the previous day carries its tail
// into the newer block, mirroring the sleep logic above.
function walkSpans(day, isToday, otherDay, isNewer) {
  const spans = [];
  const onDay = (iso) => localDate(iso) === day.date;
  const nowMinutes = () => localMinutes(new Date().toISOString());
  for (const e of day.entries) {
    if (e.kind !== "walk") continue;
    const start = onDay(e.startedAt) ? localMinutes(e.startedAt) : 0;
    const end = e.endedAt
      ? (onDay(e.endedAt) ? localMinutes(e.endedAt) : 1440)
      : (isToday ? nowMinutes() : 1440);
    spans.push([start, Math.max(end, start + 5)]);
  }
  if (otherDay && isNewer) {
    for (const e of otherDay.entries) {
      if (e.kind !== "walk" || onDay(e.startedAt)) continue;
      const crosses = !e.endedAt || onDay(e.endedAt);
      if (!crosses) continue;
      const end = e.endedAt ? localMinutes(e.endedAt) : (isToday ? nowMinutes() : 1440);
      if (end > 0) spans.push([0, Math.max(end, 5)]);
    }
  }
  return spans;
}

// Shape encodes semantics (owner decision 2026-12-13): a process with a
// duration is a bar, a one-off fact is a dot. Timed feedings with a known
// end are bars; instant feedings (water/solids, endedAt == startedAt) and
// unfinished ones are dots. Walks and sleep are always processes; diapers
// are always dots.
function feedingSpans(day) {
  const spans = [];
  const onDay = (iso) => localDate(iso) === day.date;
  for (const e of day.entries) {
    if (e.kind !== "feeding" || !e.endedAt || e.endedAt === e.startedAt) continue;
    const start = onDay(e.startedAt) ? localMinutes(e.startedAt) : 0;
    const end = onDay(e.endedAt) ? localMinutes(e.endedAt) : 1440;
    spans.push([start, Math.max(end, start + 5)]);
  }
  return spans;
}

// Interval helpers for the strip's main lane: a walk shares it with sleep
// and feedings, and the overlaps must be split out so their striped segment
// replaces the two plain segments instead of stacking translucent bars.
function subtractSpans(spans, cuts) {
  let parts = spans.map(([a, b]) => [a, b]);
  for (const [ca, cb] of cuts) {
    const next = [];
    for (const [a, b] of parts) {
      if (cb <= a || ca >= b) {
        next.push([a, b]);
        continue;
      }
      if (ca > a) next.push([a, ca]);
      if (cb < b) next.push([cb, b]);
    }
    parts = next;
  }
  return parts.filter(([a, b]) => b > a);
}

function intersectSpans(as, bs) {
  const out = [];
  for (const [a1, b1] of as) {
    for (const [a2, b2] of bs) {
      const a = Math.max(a1, a2);
      const b = Math.min(b1, b2);
      if (b > a) out.push([a, b]);
    }
  }
  return out;
}

function strip(day, isToday, otherDay, isNewer) {
  const pct = (min) => (Math.min(1440, Math.max(0, min)) / 1440) * 100;
  const bar = (a, b, cls) =>
    `<div class="absolute top-[0.3rem] h-6 rounded-sm ${cls}" style="left:${pct(a)}%;width:${pct(b) - pct(a)}%"></div>`;
  const sleep = sleepIntervals(day, isToday, otherDay, isNewer);
  const feed = feedingSpans(day);
  const walk = walkSpans(day, isToday, otherDay, isNewer);
  // One bar lane for every process (owner decision 2026-12-13 walked back
  // 2026-12-29: walks live here too, not in a separate lane). Sleep and
  // feeding never overlap each other; where a walk lands on either, that
  // segment is striped diagonally in the two event colors (owner decision
  // 2026-12-29: no color mixing — both colors are already in the legend).
  const bars = [
    ...subtractSpans(sleep, walk).map(([a, b]) => bar(a, b, "bg-(--color-sleep)/70")),
    ...subtractSpans(feed, walk).map(([a, b]) => bar(a, b, "bg-(--color-feed)/70")),
    ...subtractSpans(walk, [...sleep, ...feed]).map(([a, b]) => bar(a, b, "bg-(--color-walk)/70")),
    ...intersectSpans(sleep, walk).map(([a, b]) => bar(a, b, "strip-walk-sleep")),
    ...intersectSpans(feed, walk).map(([a, b]) => bar(a, b, "strip-walk-feed")),
  ].join("");
  const dots = day.entries
    .filter((e) => e.kind === "feeding" && !(e.endedAt && e.endedAt !== e.startedAt))
    .map((e) => `<div class="absolute top-[0.675rem] h-3 w-3 -translate-x-1/2 rounded-full bg-(--color-feed)" style="left:${pct(localMinutes(e.startedAt))}%"></div>`)
    .join("");
  const diaperDots = day.entries
    .filter((e) => e.kind === "diaper")
    .map((e) => `<div class="absolute top-[2rem] h-3 w-3 -translate-x-1/2 rounded-full bg-(--color-diaper)" style="left:${pct(localMinutes(e.startedAt))}%"></div>`)
    .join("");
  const now = isToday
    ? `<div class="absolute inset-y-0 w-px bg-(--color-text)" style="left:${pct(localMinutes(new Date().toISOString()))}%"></div>`
    : "";
  return `
    <div class="mt-3 rounded-xl border border-(--color-border) bg-(--color-surface)/50 px-3 pb-2 pt-2">
      <div class="relative h-[3rem]">${bars}${dots}${diaperDots}${now}</div>
      ${axis()}
      ${stripLegend()}
    </div>`;
}

// Time axis: a tick for every hour, a number every third hour. Edge
// labels/ticks hug the borders instead of overflowing them.
function axis() {
  let marks = "";
  for (let h = 0; h <= 24; h++) {
    const left = (h / 24) * 100;
    // Full literal class strings: Tailwind's scanner cannot see classes
    // glued to a template interpolation.
    const tickCls = h === 24
      ? "absolute top-0 h-1 w-px -translate-x-full bg-(--color-border-strong)"
      : "absolute top-0 h-1 w-px bg-(--color-border-strong)";
    marks += `<div class="${tickCls}" style="left:${left}%"></div>`;
    if (h % 3 === 0) {
      const labelCls = h === 0
        ? "absolute top-1"
        : h === 24
          ? "absolute top-1 -translate-x-full"
          : "absolute top-1 -translate-x-1/2";
      marks += `<span class="${labelCls}" style="left:${left}%">${h}</span>`;
    }
  }
  return `<div class="relative h-5 text-[10px] tabular-nums text-(--color-text-faint)">${marks}</div>`;
}

// Legend swatches repeat the mark shapes (bar = process, dot = fact), so
// the chart stays readable without relying on color alone. One swatch per
// kind (owner decision): instant feedings are dots on the chart but share
// the feeding color, so the bar alone identifies the kind in the legend.
function stripLegend() {
  const item = (swatch, label) =>
    `<span class="inline-flex items-center gap-1.5">${swatch}${label}</span>`;
  return `
    <div class="mt-1.5 flex flex-wrap items-center justify-center gap-x-4 gap-y-1 text-[11px] text-(--color-text-muted)">
      ${item('<span class="h-2 w-4 rounded-sm bg-(--color-sleep)/70"></span>', t("kind.sleep"))}
      ${item('<span class="h-2 w-4 rounded-sm bg-(--color-feed)/70"></span>', t("kind.feeding"))}
      ${item('<span class="h-2 w-4 rounded-sm bg-(--color-walk)/70"></span>', t("kind.walk"))}
      ${item('<span class="h-2.5 w-2.5 rounded-full bg-(--color-diaper)"></span>', t("kind.diaper"))}
    </div>`;
}

// --- entry list + detail sheet ---

function entryList(day, isToday) {
  if (day.entries.length === 0) {
    return `<p class="mt-3 rounded-xl border border-dashed border-(--color-border) px-4 py-6 text-center text-sm text-(--color-text-faint)">${t("day_no_entries")}</p>`;
  }
  // Newest first (owner decision 2026-12-13): with Today above Yesterday,
  // the two blocks read as one continuous newest→oldest list. The API
  // stays chronological per spec §5.4; the display order is reversed here.
  const rows = [...day.entries].reverse().map((e) => `
    <button type="button" data-entry="${esc(e.id)}" data-day="${isToday ? "today" : "yesterday"}"
            class="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left transition-colors hover:bg-(--color-surface-2)">
      <span class="w-12 shrink-0 text-xs tabular-nums text-(--color-text-faint)">${fmtTime(e.startedAt)}</span>
      <span class="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg text-lg ${KIND_CHIP[e.kind] || ""}" aria-hidden="true">${KIND_EMOJI[e.kind] || ""}</span>
      <span class="min-w-0 flex-1 truncate text-sm text-(--color-text)">${esc(e.summary)}</span>
      ${e.unfinished ? `<span class="shrink-0 rounded-full bg-(--color-warning-bg)/10 px-2 py-0.5 text-[10px] font-medium text-(--color-warning-text)">${t("entry.unfinished")}</span>` : ""}
    </button>`).join("");
  return `<div class="mt-2 divide-y divide-(--color-border)/60 rounded-xl border border-(--color-border) bg-(--color-surface)/50">${rows}</div>`;
}

function openDetailSheet(entry) {
  clientlog.log("entry_open", { kind: entry.kind, id: entry.id });
  sheet.openSheet({
    title: t("entry_detail_title"),
    build: (body, ctl) => renderDetail(body, ctl, entry),
  });
}

function renderDetail(body, ctl, entry) {
  const ro = store.isReadOnly();
  const canFinish = entry.kind === "feeding" && entry.unfinished && TIMED_TYPES.has(entry.type);
  body.innerHTML = `
    <div class="space-y-4">
      <div class="flex items-start gap-3">
        <span class="flex h-12 w-12 shrink-0 items-center justify-center rounded-xl text-3xl ${KIND_CHIP[entry.kind] || ""}" aria-hidden="true">${KIND_EMOJI[entry.kind] || ""}</span>
        <div class="min-w-0">
          <p class="text-base font-semibold text-(--color-text)">${t("kind." + entry.kind)}</p>
          <p class="text-sm text-(--color-text-muted)">${esc(entry.summary)}</p>
        </div>
      </div>
      <dl class="space-y-1.5 text-sm">
        <div class="flex justify-between gap-3"><dt class="text-(--color-text-faint)">${t("entry_started")}</dt><dd class="text-(--color-text)">${fmtDateTime(entry.startedAt)}</dd></div>
        <div class="flex justify-between gap-3"><dt class="text-(--color-text-faint)">${t("entry_ended")}</dt><dd class="text-(--color-text)">${entry.endedAt ? fmtDateTime(entry.endedAt) : t("entry.unfinished")}</dd></div>
        ${entry.loggedBy ? `<div class="flex justify-between gap-3"><dt class="text-(--color-text-faint)">${t("entry_logged_by_label")}</dt><dd class="text-(--color-text)">${esc(entry.loggedBy)}</dd></div>` : ""}
      </dl>
      ${ro ? "" : `
      <div class="flex flex-col gap-2">
        ${canFinish ? `<button type="button" class="finish-btn w-full rounded-xl bg-(--color-feed) px-4 py-3 text-base font-semibold text-white transition-opacity hover:opacity-90">${t("entry_finish_action")}</button>` : ""}
        <button type="button" class="delete-btn w-full rounded-xl border border-(--color-danger-border) px-4 py-2.5 text-sm font-medium text-(--color-danger-text) transition-colors hover:bg-(--color-danger-bg)">${t("delete_button")}</button>
      </div>`}
    </div>`;

  body.querySelector(".delete-btn")?.addEventListener("click", async () => {
    const ok = await confirmDialog({
      title: t("delete_button"),
      message: t("delete_confirm_message"),
      confirmLabel: t("delete_button"),
      danger: true,
    });
    if (!ok) return;
    await doWrite(null, async () => {
      await api.del(`/api/entries/${entry.kind}/${entry.id}`);
      await store.refreshAfterWrite();
      showToast(t("entry_deleted_toast"), { type: "success" });
      ctl.close();
    }).catch(() => {});
  });

  body.querySelector(".finish-btn")?.addEventListener("click", () => {
    ctl.markDirty();
    renderFinishForm(body, ctl, entry);
  });
}

// "Указать окончание" (§4.4): finish_feeding with the id and a REQUIRED
// endedAt within start + 4 h (and at most +1 h into the future).
function renderFinishForm(body, ctl, entry) {
  const startMs = Date.parse(entry.startedAt);
  const maxEnd = new Date(Math.min(startMs + 4 * 3600000, Date.now() + 3600000));
  const isBreast = entry.type === "breast";
  const both = isBreast && entry.breastSide === "both";
  const isBottle = entry.type === "expressed_milk" || entry.type === "formula";

  body.innerHTML = `
    <div class="space-y-4">
      <h3 class="text-base font-semibold text-(--color-text)">${t("entry_finish_title")}</h3>
      <div>
        <p class="mb-1.5 text-sm font-medium text-(--color-text-muted)">${t("entry_end_time")}</p>
        <input name="endedAt" type="datetime-local" required class="w-full rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3.5 py-2.5 text-sm" />
      </div>
      ${both ? `
      <div class="space-y-3">
        ${stepperRow("leftMinutes", t("breast.left"), 1, 120, 1, 10)}
        ${stepperRow("rightMinutes", t("breast.right"), 1, 120, 1, 10)}
      </div>` : ""}
      ${isBottle ? `
      <div class="space-y-3">
        ${stepperRow("eatenMl", t("feeding_eaten_ml"), 0, 500, 10, 0)}
        ${stepperRow("offeredMl", t("feeding_offered_ml"), 0, 500, 10, 0)}
      </div>` : ""}
      <input name="note" type="text" placeholder="${t("note_placeholder")}" class="w-full rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3.5 py-2.5 text-sm" />
      <p class="validation hidden text-sm text-(--color-danger-text)"></p>
      <button type="button" class="save-btn w-full rounded-xl bg-(--color-feed) px-4 py-3 text-base font-semibold text-white transition-opacity hover:opacity-90">${t("save_button")}</button>
    </div>`;

  wireSteppers(body, (min, max) => showToast(t("value_clamped", min, max), { type: "info" }));
  const endInput = body.querySelector('[name="endedAt"]');
  endInput.value = toLocalInput(new Date(Math.min(Date.now(), maxEnd.getTime())));
  endInput.max = toLocalInput(maxEnd);
  endInput.min = toLocalInput(new Date(startMs));
  endInput.addEventListener("input", () => ctl.markDirty());

  const num = (name) => {
    const el = body.querySelector(`[data-step="${name}"] input`);
    return el ? Number(el.value) : null;
  };
  const validation = body.querySelector(".validation");
  const saveBtn = body.querySelector(".save-btn");

  function validate() {
    let problem = "";
    if (!endInput.value) problem = t("entry_end_required");
    else if (isBottle && !(num("eatenMl") > 0)) problem = t("feeding_eaten_required");
    else if (isBottle && num("offeredMl") > 0 && num("eatenMl") > num("offeredMl")) problem = t("feeding_eaten_gt_offered");
    validation.textContent = problem;
    validation.classList.toggle("hidden", !problem);
    saveBtn.disabled = !!problem;
    saveBtn.classList.toggle("opacity-60", !!problem);
    return !problem;
  }
  body.addEventListener("input", validate);
  validate();

  saveBtn.addEventListener("click", async () => {
    if (!validate()) return;
    const patch = { feedingId: entry.id, endedAt: new Date(endInput.value).toISOString() };
    if (both) {
      patch.leftMinutes = num("leftMinutes");
      patch.rightMinutes = num("rightMinutes");
    }
    if (isBottle) {
      patch.eatenMl = num("eatenMl");
      if (num("offeredMl") > 0) patch.offeredMl = num("offeredMl");
    }
    const note = body.querySelector('[name="note"]').value.trim();
    if (note) patch.note = note;
    await doWrite(saveBtn, async () => {
      const res = await api.post("/api/feedings/finish", patch);
      const startFields = { type: entry.type, startedAt: entry.startedAt };
      if (entry.breastSide) startFields.breastSide = entry.breastSide;
      await afterWrite(t("undo_feeding_finished"), undo.revertFinishFeeding(res.feeding, startFields));
      showToast(t("entry_finished_toast"), { type: "success" });
      ctl.close();
    }).catch(() => {});
  });
}
