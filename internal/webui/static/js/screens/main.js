// Main screen (P2, §7.2): full-width action buttons ≥96 px, open
// feeding/sleep/walk turn active with live timers (clock skew corrected by
// serverTime, S-43), all fit a 360×640 viewport. Sheets: feeding type
// picker / finish, diaper, sleep finish / stale, walk stale (§5.2–5.3, §8).
import * as api from "../api.js";
import * as store from "../store.js";
import * as sheet from "../sheet.js";
import * as undo from "../undo.js";
import { doWrite, afterWrite } from "../write.js";
import { stepperRow, wireSteppers, toLocalInput } from "../form.js";
import { showToast } from "../toast.js";
import { confirmDialog } from "../dialog.js";
import { t, fmtTime, fmtAgo } from "../i18n.js";
import * as clientlog from "../clientlog.js";

let container = null;
let state = null;
let skew = 0; // serverTime − Date.now() at fetch, for honest timers
let tickTimer = null;
let unsubs = [];
let offline = false;
// Session-memory "last used" hints (§5.2–5.3); device storage holds only
// the §4.1 preference keys, so these live in memory.
let lastType = "breast";
let lastFormula = "";
let lastPlace = "";

const FEED_TYPES = [
  { type: "breast", emoji: "🤱", key: "feeding.type.breast" },
  { type: "expressed_milk", emoji: "🍼", key: "feeding.type.expressed_milk" },
  { type: "formula", emoji: "🥛", key: "feeding.type.formula" },
  { type: "water", emoji: "💧", key: "feeding.type.water" },
  { type: "solids", emoji: "🥣", key: "feeding.type.solids" },
];

export function mount(el) {
  container = el;
  state = store.get("state") || null;
  if (state) skew = Date.parse(state.serverTime) - Date.now();
  render();
  unsubs = [
    store.on("update:state", (s) => {
      state = s;
      skew = Date.parse(s.serverTime) - Date.now();
      render();
    }),
    store.on("readonly", render),
    store.on("offline", (v) => {
      offline = v;
      render();
    }),
    store.on("child", () => {
      state = store.get("state") || null;
      render();
    }),
  ];
  window.addEventListener("baby:lang", render);
  tickTimer = setInterval(tick, 1000);
}

export function unmount() {
  clearInterval(tickTimer);
  for (const u of unsubs) u();
  unsubs = [];
  window.removeEventListener("baby:lang", render);
  container = null;
}

// Daily vitamin D reminder. A tap stores the dismissal time on this device
// (localStorage baby-terminal-vitd-done, spec §4.1); the reminder is due
// again once the local clock passes the next 08:00. Per device, not shared:
// the terminal holds no baby data (C3), so there is no server-side state.
const VITD_KEY = "baby-terminal-vitd-done";
const VITD_HOUR = 8;
let vitdShown = false;

function vitdDue(now = new Date()) {
  const periodStart = new Date(now);
  periodStart.setHours(VITD_HOUR, 0, 0, 0);
  if (periodStart > now) periodStart.setDate(periodStart.getDate() - 1);
  let done = 0;
  try {
    done = Number(localStorage.getItem(VITD_KEY)) || 0;
  } catch {
    // storage unavailable: keep showing the reminder
  }
  return done < periodStart.getTime();
}

function tick() {
  if (!container) return;
  // The reminder reappears at 08:00 even if the screen stays open.
  if (state && vitdDue() !== vitdShown) render();
  for (const el of container.querySelectorAll("[data-timer-start]")) {
    const start = Date.parse(el.dataset.timerStart);
    el.textContent = clock(Date.now() + skew - start);
  }
}

function clock(ms) {
  const total = Math.max(0, Math.floor(ms / 1000));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const pad = (n) => String(n).padStart(2, "0");
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`;
}

function disabled() {
  return offline || store.isReadOnly();
}

function render() {
  if (!container) return;
  if (!state) {
    container.innerHTML = `
      <div class="flex flex-col gap-3 p-4">
        <div class="skeleton h-24 animate-shimmer"></div>
        <div class="skeleton h-24 animate-shimmer"></div>
        <div class="skeleton h-24 animate-shimmer"></div>
      </div>`;
    return;
  }

  const ro = store.isReadOnly();
  const dis = disabled() ? "opacity-60 cursor-not-allowed" : "";
  const open = state.openFeeding;
  const openSleep = state.openSleep;
  const stale = state.staleSleep;
  const openWalk = state.openWalk;
  const staleWalk = state.staleWalk;

  const feedTitle = open
    ? open.breastSide
      ? t("feeding_finish_action_side", t("breast." + open.breastSide))
      : t("feeding_finish_action")
    : t("feeding_start_action");
  const feedSub = open
    ? `<span data-timer-start="${open.startedAt}" class="text-2xl font-bold tabular-nums">00:00</span>`
    : state.lastFeeding
      ? t("last_feeding", fmtAgo(state.lastFeeding.startedAt))
      : t("feeding_empty_hint");

  const sleepTitle = stale
    ? t("sleep_stale_action", fmtTime(stale.startedAt))
    : openSleep
      ? t("sleep_finish_action")
      : t("sleep_start_action");
  const sleepSub = openSleep
    ? `<span data-timer-start="${openSleep.startedAt}" class="text-2xl font-bold tabular-nums">00:00</span>`
    : state.lastSleepEnd
      ? t("last_sleep", fmtAgo(state.lastSleepEnd))
      : t("sleep_empty_hint");

  const walkTitle = staleWalk
    ? t("walk_stale_action", fmtTime(staleWalk.startedAt))
    : openWalk
      ? t("walk_finish_action")
      : t("walk_start_action");
  const walkSub = openWalk
    ? `<span data-timer-start="${openWalk.startedAt}" class="text-2xl font-bold tabular-nums">00:00</span>`
    : state.lastWalkEnd
      ? t("last_walk", fmtAgo(state.lastWalkEnd))
      : t("walk_empty_hint");

  const activeFeed = open
    ? "border-2 border-(--color-feed) bg-(--color-feed)/15 text-(--color-feed-text)"
    : "border border-(--color-border) bg-(--color-surface)/70 text-(--color-text)";
  const activeSleep = openSleep || stale
    ? "border-2 border-(--color-sleep) bg-(--color-sleep)/15 text-(--color-sleep-text)"
    : "border border-(--color-border) bg-(--color-surface)/70 text-(--color-text)";
  const activeWalk = openWalk || staleWalk
    ? "border-2 border-(--color-walk) bg-(--color-walk)/15 text-(--color-walk-text)"
    : "border border-(--color-border) bg-(--color-surface)/70 text-(--color-text)";

  vitdShown = vitdDue();

  container.innerHTML = `
    <div class="flex flex-col gap-3 p-4">
      ${ro ? `<div class="rounded-lg bg-(--color-surface-2) px-3 py-2 text-center text-xs font-medium text-(--color-text-muted)">${t("readonly_chip")}</div>` : ""}
      ${vitdShown ? `<button type="button" data-act="vitd"
              class="flex items-center gap-3 rounded-2xl border border-(--color-border) bg-(--color-surface-2) px-4 py-3 text-left text-(--color-text)">
        <span class="text-2xl" aria-hidden="true">💧</span>
        <span class="min-w-0 flex-1 text-base font-medium leading-tight">${t("vitd_reminder")}</span>
      </button>` : ""}
      <button type="button" data-act="feeding" ${disabled() ? "disabled" : ""}
              class="flex min-h-24 items-center gap-4 rounded-2xl px-5 py-4 text-left transition-colors ${activeFeed} ${dis}">
        <span class="flex h-12 w-12 shrink-0 items-center justify-center rounded-xl bg-(--color-feed)/15 text-3xl" aria-hidden="true">🍼</span>
        <span class="min-w-0 flex-1">
          <span class="block text-lg font-semibold leading-tight">${feedTitle}</span>
          <span class="mt-1 block text-sm opacity-80">${feedSub}</span>
        </span>
      </button>
      <button type="button" data-act="diaper" ${disabled() ? "disabled" : ""}
              class="flex min-h-24 items-center gap-4 rounded-2xl border border-(--color-border) bg-(--color-surface)/70 px-5 py-4 text-left text-(--color-text) transition-colors ${dis}">
        <span class="flex h-12 w-12 shrink-0 items-center justify-center rounded-xl bg-(--color-diaper)/15 text-3xl" aria-hidden="true">🧷</span>
        <span class="min-w-0 flex-1">
          <span class="block text-lg font-semibold leading-tight">${t("diaper_action")}</span>
          <span class="mt-1 block text-sm text-(--color-text-muted)">${state.lastDiaper ? t("last_diaper", fmtAgo(state.lastDiaper.changedAt)) : t("diaper_empty_hint")}</span>
        </span>
      </button>
      <button type="button" data-act="sleep" ${disabled() ? "disabled" : ""}
              class="flex min-h-24 items-center gap-4 rounded-2xl px-5 py-4 text-left transition-colors ${activeSleep} ${dis}">
        <span class="flex h-12 w-12 shrink-0 items-center justify-center rounded-xl bg-(--color-sleep)/15 text-3xl" aria-hidden="true">😴</span>
        <span class="min-w-0 flex-1">
          <span class="block text-lg font-semibold leading-tight">${sleepTitle}</span>
          <span class="mt-1 block text-sm opacity-80">${sleepSub}</span>
        </span>
      </button>
      <button type="button" data-act="walk" ${disabled() ? "disabled" : ""}
              class="flex min-h-24 items-center gap-4 rounded-2xl px-5 py-4 text-left transition-colors ${activeWalk} ${dis}">
        <span class="flex h-12 w-12 shrink-0 items-center justify-center rounded-xl bg-(--color-walk)/15 text-3xl" aria-hidden="true">👟</span>
        <span class="min-w-0 flex-1">
          <span class="block text-lg font-semibold leading-tight">${walkTitle}</span>
          <span class="mt-1 block text-sm opacity-80">${walkSub}</span>
        </span>
      </button>
      ${state.extraOpenFeedings > 0 ? `<a href="#/day" class="text-center text-sm font-medium text-(--color-accent-emphasis)">${t("extra_open_feedings", state.extraOpenFeedings)}</a>` : ""}
    </div>`;

  container.querySelector('[data-act="vitd"]')?.addEventListener("click", () => {
    try {
      localStorage.setItem(VITD_KEY, String(Date.now()));
    } catch {
      // storage unavailable: the reminder just comes back on next render
    }
    render();
  });
  container.querySelector('[data-act="feeding"]').addEventListener("click", onFeedingTap);
  container.querySelector('[data-act="diaper"]').addEventListener("click", onDiaperTap);
  container.querySelector('[data-act="sleep"]').addEventListener("click", onSleepTap);
  container.querySelector('[data-act="walk"]').addEventListener("click", onWalkTap);
  tick();
}

// --- feeding ---

function onFeedingTap() {
  clientlog.log("feeding_tap", { open: !!state?.openFeeding });
  if (state?.openFeeding) openFinishSheet(state.openFeeding);
  else openTypePicker();
}

function openTypePicker() {
  sheet.openSheet({
    title: t("feeding_start_action"),
    build: (body, ctl) => {
      body.innerHTML = `
        <div class="grid grid-cols-2 gap-2">
          ${FEED_TYPES.map((f) => `
            <button type="button" data-type="${f.type}"
                    class="flex min-h-16 flex-col items-center justify-center gap-1 rounded-xl border px-3 py-3 text-sm font-medium transition-colors
                           ${f.type === lastType ? "border-(--color-accent-emphasis) bg-(--color-accent)/10 text-(--color-accent-emphasis)" : "border-(--color-border) bg-(--color-surface-2)/50 text-(--color-text) hover:bg-(--color-surface-2)"}">
              <span class="text-2xl" aria-hidden="true">${f.emoji}</span>${t(f.key)}
            </button>`).join("")}
        </div>
        <div class="picker-detail mt-4"></div>`;
      const detail = body.querySelector(".picker-detail");
      const ON = ["border-(--color-accent-emphasis)", "bg-(--color-accent)/10", "text-(--color-accent-emphasis)"];
      const OFF = ["border-(--color-border)", "bg-(--color-surface-2)/50", "text-(--color-text)", "hover:bg-(--color-surface-2)"];
      for (const btn of body.querySelectorAll("[data-type]")) {
        btn.addEventListener("click", () => {
          lastType = btn.dataset.type;
          for (const b of body.querySelectorAll("[data-type]")) {
            const on = b === btn;
            b.classList.remove(...(on ? OFF : ON));
            b.classList.add(...(on ? ON : OFF));
          }
          ctl.markDirty();
          renderTypeDetail(detail, btn.dataset.type, ctl);
        });
      }
      if (lastType) renderTypeDetail(detail, lastType, ctl);
    },
  });
}

function renderTypeDetail(detail, type, ctl) {
  if (type === "breast") {
    detail.innerHTML = `
      <p class="mb-2 text-sm font-medium text-(--color-text-muted)">${t("feeding_side_question")}</p>
      <div class="grid grid-cols-2 gap-2">
        ${["left", "right"].map((s) => `
          <button type="button" data-side="${s}" class="min-h-14 rounded-xl border border-(--color-border) bg-(--color-surface-2)/50 px-3 py-3 text-sm font-medium text-(--color-text) transition-colors hover:bg-(--color-surface-2)">
            ${t("breast." + s)}
          </button>`).join("")}
      </div>`;
    for (const btn of detail.querySelectorAll("[data-side]")) {
      btn.addEventListener("click", async () => {
        const side = btn.dataset.side;
        await doWrite(btn, async () => {
          const res = await api.post("/api/feedings/start", { type: "breast", breastSide: side });
          await afterWrite(t("undo_feeding_started"), undo.revertDelete("feeding", res.feeding.feedingId));
          ctl.close();
        }).catch(() => {});
      });
    }
    return;
  }

  if (type === "expressed_milk" || type === "formula") {
    detail.innerHTML = `
      <div class="space-y-3">
        ${stepperRow("offeredMl", t("feeding_offered_ml"), 0, 500, 10, 0)}
        ${type === "formula" ? `<input name="formulaName" type="text" placeholder="${t("feeding_formula_name")}" value="${lastFormula}"
          class="w-full rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3.5 py-2.5 text-sm" />` : ""}
        <button type="button" class="start-btn w-full rounded-xl bg-(--color-feed) px-4 py-3 text-base font-semibold text-white transition-opacity hover:opacity-90">${t("feeding_start_button")}</button>
      </div>`;
    wireSteppersWithWarn(detail);
    detail.querySelector(".start-btn").addEventListener("click", async (e) => {
      const offered = Number(detail.querySelector('[data-step="offeredMl"] input').value) || 0;
      const formulaName = detail.querySelector('[name="formulaName"]')?.value.trim() || "";
      if (formulaName) lastFormula = formulaName;
      const entry = { type };
      if (offered > 0) entry.offeredMl = offered;
      if (formulaName) entry.formulaName = formulaName;
      await doWrite(e.target, async () => {
        const res = await api.post("/api/feedings/start", entry);
        await afterWrite(t("undo_feeding_started"), undo.revertDelete("feeding", res.feeding.feedingId));
        ctl.close();
      }).catch(() => {});
    });
    return;
  }

  if (type === "water") {
    detail.innerHTML = `
      <div class="space-y-3">
        ${stepperRow("eatenMl", t("feeding_eaten_ml"), 0, 500, 10, 30)}
        <button type="button" class="save-btn w-full rounded-xl bg-(--color-feed) px-4 py-3 text-base font-semibold text-white transition-opacity hover:opacity-90">${t("save_button")}</button>
      </div>`;
    wireSteppersWithWarn(detail);
    detail.querySelector(".save-btn").addEventListener("click", async (e) => {
      const eaten = Number(detail.querySelector('[data-step="eatenMl"] input').value) || 0;
      if (eaten <= 0) {
        showToast(t("feeding_water_needs_ml"), { type: "error" });
        return;
      }
      await doWrite(e.target, async () => {
        const res = await api.post("/api/feedings", { type: "water", eatenMl: eaten });
        await afterWrite(t("undo_water_logged"), undo.revertDelete("feeding", res.feeding.feedingId));
        ctl.close();
      }).catch(() => {});
    });
    return;
  }

  // solids
  detail.innerHTML = `
    <div class="space-y-3">
      <div class="foods space-y-2"></div>
      <button type="button" class="add-food w-full rounded-xl border border-dashed border-(--color-border-strong) px-3 py-2.5 text-sm font-medium text-(--color-text-muted) hover:bg-(--color-surface-2)">${t("feeding_add_food")}</button>
      <button type="button" class="save-btn w-full rounded-xl bg-(--color-feed) px-4 py-3 text-base font-semibold text-white transition-opacity hover:opacity-90">${t("save_button")}</button>
    </div>`;
  const foods = detail.querySelector(".foods");
  const addFood = () => {
    const row = document.createElement("div");
    row.className = "flex items-center gap-2";
    row.innerHTML = `
      <input name="food" type="text" placeholder="${t("feeding_food_name")}" class="min-w-0 flex-1 rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3 py-2.5 text-sm" />
      <input name="eatenG" type="number" min="0" max="500" placeholder="${t("feeding_grams")}" class="w-20 rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-2 py-2.5 text-sm" />
      <label class="flex items-center gap-1 text-xs text-(--color-text-muted)"><input name="firstTime" type="checkbox" />${t("feeding_first_time")}</label>`;
    foods.appendChild(row);
  };
  addFood();
  detail.querySelector(".add-food").addEventListener("click", addFood);
  detail.querySelector(".save-btn").addEventListener("click", async (e) => {
    const items = [];
    for (const row of foods.children) {
      const food = row.querySelector('[name="food"]').value.trim();
      if (!food) continue;
      const g = Number(row.querySelector('[name="eatenG"]').value);
      items.push({ food, ...(g > 0 ? { eatenG: g } : {}), ...(row.querySelector('[name="firstTime"]').checked ? { firstTime: true } : {}) });
    }
    if (items.length === 0) {
      showToast(t("feeding_solids_need_food"), { type: "error" });
      return;
    }
    await doWrite(e.target, async () => {
      const res = await api.post("/api/feedings", { type: "solids", foods: items });
      await afterWrite(t("undo_solids_logged"), undo.revertDelete("feeding", res.feeding.feedingId));
      ctl.close();
    }).catch(() => {});
  });
}

// --- finish feeding sheet (§5.2) ---

function openFinishSheet(f) {
  const startedMs = Date.parse(f.startedAt);
  const elapsedMin = Math.max(1, Math.round((Date.now() + skew - startedMs) / 60000));
  const isBreast = f.type === "breast";
  const maxEnd = new Date(Math.min(startedMs + 4 * 3600000, Date.now() + 3600000));

  sheet.openSheet({
    title: t("feeding_finish_title"),
    build: (body, ctl) => {
      let side = f.breastSide || "left";
      body.innerHTML = `
        <div class="space-y-4">
          ${isBreast ? `
          <div class="grid grid-cols-3 gap-2">
            ${["left", "right", "both"].map((s) => `
              <button type="button" data-side="${s}" class="side-btn min-h-12 rounded-xl border px-3 py-2.5 text-sm font-medium transition-colors ${s === side ? "border-(--color-feed) bg-(--color-feed)/15 text-(--color-feed-text)" : "border-(--color-border) text-(--color-text)"}">${t("breast." + s)}</button>`).join("")}
          </div>
          <div class="minutes space-y-3"></div>` : `
          <div class="space-y-3">
            ${stepperRow("eatenMl", t("feeding_eaten_ml"), 0, 500, 10, f.eatenMl ?? 0)}
            ${stepperRow("offeredMl", t("feeding_offered_ml"), 0, 500, 10, f.offeredMl ?? 0)}
            <input name="formulaName" type="text" placeholder="${t("feeding_formula_name")}" value="${f.formulaName || lastFormula}"
                   class="w-full rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3.5 py-2.5 text-sm" />
          </div>`}
          <div>
            <button type="button" class="time-toggle text-sm font-medium text-(--color-accent-emphasis)">${t("change_end_time")}</button>
            <input name="endedAt" type="datetime-local" hidden class="mt-2 w-full rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3.5 py-2.5 text-sm" />
          </div>
          <input name="note" type="text" placeholder="${t("note_placeholder")}" class="w-full rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3.5 py-2.5 text-sm" />
          <p class="validation hidden text-sm text-(--color-danger-text)"></p>
          <button type="button" class="save-btn w-full rounded-xl bg-(--color-feed) px-4 py-3 text-base font-semibold text-white transition-opacity hover:opacity-90">${t("save_button")}</button>
          <button type="button" class="delete-btn w-full rounded-xl border border-(--color-danger-border) px-4 py-2.5 text-sm font-medium text-(--color-danger-text) hover:bg-(--color-danger-bg)">${t("feeding_delete")}</button>
        </div>`;

      const minutesEl = body.querySelector(".minutes");
      const renderMinutes = () => {
        if (!isBreast) return;
        if (side === "both") {
          const half = Math.max(1, Math.round(elapsedMin / 2));
          minutesEl.innerHTML =
            stepperRow("leftMinutes", t("breast.left"), 1, 120, 1, f.leftMinutes ?? half) +
            stepperRow("rightMinutes", t("breast.right"), 1, 120, 1, f.rightMinutes ?? half);
        } else {
          const val = side === "left" ? (f.leftMinutes ?? elapsedMin) : (f.rightMinutes ?? elapsedMin);
          minutesEl.innerHTML = stepperRow("minutes", t("breast." + side), 1, 120, 1, Math.min(120, val));
        }
        wireSteppersWithWarn(minutesEl);
      };
      renderMinutes();

      for (const btn of body.querySelectorAll(".side-btn")) {
        btn.addEventListener("click", () => {
          side = btn.dataset.side;
          ctl.markDirty();
          for (const b of body.querySelectorAll(".side-btn")) {
            const active = b.dataset.side === side;
            b.className = `side-btn min-h-12 rounded-xl border px-3 py-2.5 text-sm font-medium transition-colors ${active ? "border-(--color-feed) bg-(--color-feed)/15 text-(--color-feed-text)" : "border-(--color-border) text-(--color-text)"}`;
          }
          renderMinutes();
          validate();
        });
      }

      const endInput = body.querySelector('[name="endedAt"]');
      endInput.value = toLocalInput(new Date());
      endInput.max = toLocalInput(maxEnd);
      body.querySelector(".time-toggle").addEventListener("click", () => {
        endInput.hidden = !endInput.hidden;
        ctl.markDirty();
      });

      const validation = body.querySelector(".validation");
      const saveBtn = body.querySelector(".save-btn");
      const num = (name) => {
        const el = body.querySelector(`[data-step="${name}"] input`);
        return el ? Number(el.value) : null;
      };

      function validate() {
        let problem = "";
        if (!isBreast) {
          const eaten = num("eatenMl");
          const offered = num("offeredMl");
          if (eaten == null || eaten <= 0) problem = t("feeding_eaten_required");
          else if (offered > 0 && eaten > offered) problem = t("feeding_eaten_gt_offered");
        } else if (side === "both") {
          const l = num("leftMinutes");
          const r = num("rightMinutes");
          if (!l || !r || l < 1 || l > 120 || r < 1 || r > 120) problem = t("feeding_minutes_range");
        }
        validation.textContent = problem;
        validation.classList.toggle("hidden", !problem);
        saveBtn.disabled = !!problem;
        saveBtn.classList.toggle("opacity-60", !!problem);
        return !problem;
      }
      body.addEventListener("input", () => {
        ctl.markDirty();
        validate();
      });
      validate();

      saveBtn.addEventListener("click", async () => {
        if (!validate()) return;
        const patch = { feedingId: f.feedingId };
        if (!endInput.hidden && endInput.value) patch.endedAt = new Date(endInput.value).toISOString();
        const note = body.querySelector('[name="note"]').value.trim();
        if (note) patch.note = note;
        if (isBreast) {
          patch.breastSide = side;
          if (side === "both") {
            patch.leftMinutes = num("leftMinutes");
            patch.rightMinutes = num("rightMinutes");
          } else if (side === "left") {
            patch.leftMinutes = num("minutes");
          } else {
            patch.rightMinutes = num("minutes");
          }
        } else {
          patch.eatenMl = num("eatenMl");
          const offered = num("offeredMl");
          if (offered > 0) patch.offeredMl = offered;
          const formulaName = body.querySelector('[name="formulaName"]').value.trim();
          if (formulaName) patch.formulaName = formulaName;
        }
        await doWrite(saveBtn, async () => {
          const res = await api.post("/api/feedings/finish", patch);
          const startFields = { type: f.type, startedAt: f.startedAt };
          if (f.breastSide) startFields.breastSide = f.breastSide;
          if (f.offeredMl != null) startFields.offeredMl = f.offeredMl;
          if (f.formulaName) startFields.formulaName = f.formulaName;
          await afterWrite(t("undo_feeding_finished"), undo.revertFinishFeeding(res.feeding, startFields));
          ctl.close();
        }).catch(() => {});
      });

      body.querySelector(".delete-btn").addEventListener("click", async () => {
        const ok = await confirmDialog({
          title: t("feeding_delete"),
          message: t("delete_confirm_message"),
          confirmLabel: t("delete_button"),
          danger: true,
        });
        if (!ok) return;
        await doWrite(null, async () => {
          await api.del(`/api/entries/feeding/${f.feedingId}`);
          await store.refreshAfterWrite();
          showToast(t("feeding_deleted"), { type: "success" });
          ctl.close();
        }).catch(() => {});
      });
    },
  });
}

// --- diaper (§5.3) ---

function onDiaperTap() {
  clientlog.log("diaper_tap");
  sheet.openSheet({
    title: t("diaper_action"),
    build: (body, ctl) => {
      body.innerHTML = `
        <div class="grid grid-cols-2 gap-2">
          ${["wet", "dry", "dirty", "mixed"].map((d) => `
            <button type="button" data-diaper="${d}" class="min-h-20 rounded-xl border border-(--color-border) bg-(--color-surface-2)/50 px-3 py-4 text-base font-semibold text-(--color-text) transition-colors hover:bg-(--color-surface-2)">
              ${t("diaper.type." + d)}
            </button>`).join("")}
        </div>
        <div class="stool-detail mt-4 space-y-3">
          <div class="stool-fields space-y-3">
          <div>
            <p class="mb-1.5 text-sm font-medium text-(--color-text-muted)">${t("diaper_stool_color")}</p>
            <div class="flex flex-wrap gap-1.5">
              ${["yellow", "green", "brown", "black", "red", "white"].map((c) => `<button type="button" data-color="${c}" class="chip rounded-full border border-(--color-border) px-3 py-1.5 text-xs font-medium text-(--color-text-muted)">${t("stool.color." + c)}</button>`).join("")}
            </div>
          </div>
          <div>
            <p class="mb-1.5 text-sm font-medium text-(--color-text-muted)">${t("diaper_stool_consistency")}</p>
            <div class="flex flex-wrap gap-1.5">
              ${["liquid", "soft", "formed", "hard"].map((c) => `<button type="button" data-consistency="${c}" class="chip rounded-full border border-(--color-border) px-3 py-1.5 text-xs font-medium text-(--color-text-muted)">${t("stool.consistency." + c)}</button>`).join("")}
            </div>
          </div>
          </div>
          <button type="button" class="save-btn w-full rounded-xl bg-(--color-diaper) px-4 py-3 text-base font-semibold text-white transition-opacity hover:opacity-90">${t("save_button")}</button>
        </div>`;

      const detail = body.querySelector(".stool-detail");
      // "wet" is preselected. Tapping a type only selects it; nothing is
      // written until Save. Stool colour/consistency apply to dirty/mixed only.
      const stoolFields = body.querySelector(".stool-fields");
      let pendingType = "wet";
      let color = "";
      let consistency = "";

      const logDiaper = async (btn, type, extra) => {
        await doWrite(btn, async () => {
          const res = await api.post("/api/diapers", { type, ...extra });
          await afterWrite(t("undo_diaper_logged"), undo.revertDelete("diaper", res.diaper.diaperId));
          ctl.close();
        }).catch(() => {});
      };

      const syncType = () => {
        for (const b of body.querySelectorAll("[data-diaper]")) {
          const on = b.dataset.diaper === pendingType;
          b.classList.toggle("border-(--color-diaper)", on);
          b.classList.toggle("bg-(--color-diaper)/15", on);
        }
        const stool = pendingType === "dirty" || pendingType === "mixed";
        stoolFields.hidden = !stool;
        if (!stool) {
          color = "";
          consistency = "";
          syncChips(body, "[data-color]", "");
          syncChips(body, "[data-consistency]", "");
        }
      };
      syncType();

      for (const btn of body.querySelectorAll("[data-diaper]")) {
        btn.addEventListener("click", () => {
          const type = btn.dataset.diaper;
          pendingType = type;
          syncType();
        });
      }
      for (const chip of body.querySelectorAll("[data-color]")) {
        chip.addEventListener("click", () => {
          ctl.markDirty();
          color = color === chip.dataset.color ? "" : chip.dataset.color;
          syncChips(body, "[data-color]", color);
        });
      }
      for (const chip of body.querySelectorAll("[data-consistency]")) {
        chip.addEventListener("click", () => {
          ctl.markDirty();
          consistency = consistency === chip.dataset.consistency ? "" : chip.dataset.consistency;
          syncChips(body, "[data-consistency]", consistency);
        });
      }
      detail.querySelector(".save-btn").addEventListener("click", (e) => {
        logDiaper(e.target, pendingType, {
          ...(color ? { stoolColor: color } : {}),
          ...(consistency ? { stoolConsistency: consistency } : {}),
        });
      });
    },
  });
}

function syncChips(body, selector, active) {
  for (const chip of body.querySelectorAll(selector)) {
    const on = chip.dataset.color === active || chip.dataset.consistency === active;
    chip.classList.toggle("border-(--color-diaper)", on);
    chip.classList.toggle("bg-(--color-diaper)/15", on);
    chip.classList.toggle("text-(--color-diaper-text)", on);
  }
}

// --- sleep (§5.3) ---

async function onSleepTap(e) {
  const btn = e.currentTarget;
  clientlog.log("sleep_tap", { open: !!state?.openSleep, stale: !!state?.staleSleep });

  if (state?.staleSleep) {
    openStaleSheet(state.staleSleep);
    return;
  }
  if (state?.openSleep) {
    const sl = state.openSleep;
    if (sl.type === "night") {
      openSleepFinishSheet(sl);
      return;
    }
    await doWrite(btn, async () => {
      const res = await api.post("/api/sleeps/finish", {});
      await afterWrite(t("undo_sleep_finished"), undo.revertFinishSleep(res.sleep, { type: sl.type, startedAt: sl.startedAt, ...(sl.place ? { place: sl.place } : {}) }));
    }).catch(() => {});
    return;
  }

  // "Начать запись сна": one tap, type auto, optional place from session memory.
  await doWrite(btn, async () => {
    const entry = { type: "auto" };
    if (lastPlace) entry.place = lastPlace;
    let res;
    try {
      res = await api.post("/api/sleeps/start", entry);
    } catch (err) {
      // An open sleep older than the fetch window (§5.3): the card says
      // "already open" but state shows none — offer the wake-up sheet.
      if (err.status === 409 && !store.get("state")?.openSleep) {
        openStaleSheet(null);
        return;
      }
      throw err;
    }
    await afterWrite(t("undo_sleep_started"), undo.revertDelete("sleep", res.sleep.sleepId));
  }).catch(() => {});
}

function openSleepFinishSheet(sl) {
  sheet.openSheet({
    title: t("sleep_finish_title"),
    build: (body, ctl) => {
      body.innerHTML = `
        <div class="space-y-4">
          ${stepperRow("wakeups", t("sleep_wakeups"), 0, 20, 1, 0)}
          <div>
            <button type="button" class="time-toggle text-sm font-medium text-(--color-accent-emphasis)">${t("change_end_time")}</button>
            <input name="endedAt" type="datetime-local" hidden class="mt-2 w-full rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3.5 py-2.5 text-sm" />
          </div>
          <button type="button" class="save-btn w-full rounded-xl bg-(--color-sleep) px-4 py-3 text-base font-semibold text-white transition-opacity hover:opacity-90">${t("sleep_finish_action")}</button>
        </div>`;
      wireSteppersWithWarn(body);
      const endInput = body.querySelector('[name="endedAt"]');
      endInput.value = toLocalInput(new Date());
      endInput.max = toLocalInput(new Date(Date.now() + 3600000));
      body.querySelector(".time-toggle").addEventListener("click", () => {
        endInput.hidden = !endInput.hidden;
        ctl.markDirty();
      });
      body.querySelector(".save-btn").addEventListener("click", async (e) => {
        const wakeups = Number(body.querySelector('[data-step="wakeups"] input').value) || 0;
        const patch = {};
        if (wakeups > 0) patch.wakeups = wakeups;
        if (!endInput.hidden && endInput.value) patch.endedAt = new Date(endInput.value).toISOString();
        await doWrite(e.target, async () => {
          const res = await api.post("/api/sleeps/finish", patch);
          await afterWrite(t("undo_sleep_finished"), undo.revertFinishSleep(res.sleep, { type: sl.type, startedAt: sl.startedAt, ...(sl.place ? { place: sl.place } : {}) }));
          ctl.close();
        }).catch(() => {});
      });
    },
  });
}

/** staleSleep sheet — also used when the card reports an open sleep older
 *  than the fetch window (sleep may be null then; no id is needed). */
function openStaleSheet(sl) {
  const startMs = sl ? Date.parse(sl.startedAt) : null;
  const maxEnd = startMs ? new Date(startMs + 16 * 3600000) : new Date(Date.now() + 3600000);
  sheet.openSheet({
    title: t("sleep_stale_title"),
    build: (body, ctl) => {
      body.innerHTML = `
        <div class="space-y-4">
          <p class="text-sm text-(--color-text-muted)">${t("sleep_stale_question")}</p>
          <input name="endedAt" type="datetime-local" required class="w-full rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3.5 py-2.5 text-sm" />
          <button type="button" class="save-btn w-full rounded-xl bg-(--color-sleep) px-4 py-3 text-base font-semibold text-white transition-opacity hover:opacity-90">${t("save_button")}</button>
          ${sl ? `<button type="button" class="delete-btn w-full rounded-xl border border-(--color-danger-border) px-4 py-2.5 text-sm font-medium text-(--color-danger-text) hover:bg-(--color-danger-bg)">${t("sleep_delete")}</button>` : ""}
        </div>`;
      const endInput = body.querySelector('[name="endedAt"]');
      endInput.value = toLocalInput(new Date(Math.min(Date.now(), maxEnd.getTime())));
      endInput.max = toLocalInput(maxEnd);
      endInput.addEventListener("input", () => ctl.markDirty());

      body.querySelector(".save-btn").addEventListener("click", async (e) => {
        if (!endInput.value) return;
        const endedAt = new Date(endInput.value);
        if (startMs && endedAt.getTime() > startMs + 16 * 3600000) {
          showToast(t("sleep_stale_range"), { type: "error" });
          return;
        }
        await doWrite(e.target, async () => {
          await api.post("/api/sleeps/finish", { endedAt: endedAt.toISOString() });
          await store.refreshAfterWrite();
          showToast(t("sleep_finished_toast"), { type: "success" });
          ctl.close();
        }).catch(() => {});
      });

      body.querySelector(".delete-btn")?.addEventListener("click", async () => {
        const ok = await confirmDialog({
          title: t("sleep_delete"),
          message: t("delete_confirm_message"),
          confirmLabel: t("delete_button"),
          danger: true,
        });
        if (!ok) return;
        await doWrite(null, async () => {
          await api.del(`/api/entries/sleep/${sl.sleepId}`);
          await store.refreshAfterWrite();
          showToast(t("sleep_deleted"), { type: "success" });
          ctl.close();
        }).catch(() => {});
      });
    },
  });
}

// --- walk ---

async function onWalkTap(e) {
  const btn = e.currentTarget;
  clientlog.log("walk_tap", { open: !!state?.openWalk, stale: !!state?.staleWalk });

  if (state?.staleWalk) {
    openWalkStaleSheet(state.staleWalk);
    return;
  }
  if (state?.openWalk) {
    const wlk = state.openWalk;
    await doWrite(btn, async () => {
      const res = await api.post("/api/walks/finish", {});
      await afterWrite(t("undo_walk_finished"), undo.revertFinishWalk(res.walk));
    }).catch(() => {});
    return;
  }

  // "Начать прогулку": one tap, no options.
  await doWrite(btn, async () => {
    let res;
    try {
      res = await api.post("/api/walks/start", {});
    } catch (err) {
      // An open walk older than the fetch window: the card says "already
      // open" but state shows none — offer the return-time sheet.
      if (err.status === 409 && !store.get("state")?.openWalk) {
        openWalkStaleSheet(null);
        return;
      }
      throw err;
    }
    await afterWrite(t("undo_walk_started"), undo.revertDelete("walk", res.walk.walkId));
  }).catch(() => {});
}

/** staleWalk sheet — also used when the card reports an open walk older
 *  than the fetch window (walk may be null then; no id is needed to close). */
function openWalkStaleSheet(wlk) {
  const startMs = wlk ? Date.parse(wlk.startedAt) : null;
  const maxEnd = startMs ? new Date(startMs + 16 * 3600000) : new Date(Date.now() + 3600000);
  sheet.openSheet({
    title: t("walk_stale_title"),
    build: (body, ctl) => {
      body.innerHTML = `
        <div class="space-y-4">
          <p class="text-sm text-(--color-text-muted)">${t("walk_stale_question")}</p>
          <input name="endedAt" type="datetime-local" required class="w-full rounded-xl border border-(--color-border-strong) bg-(--color-bg) px-3.5 py-2.5 text-sm" />
          <button type="button" class="save-btn w-full rounded-xl bg-(--color-walk) px-4 py-3 text-base font-semibold text-white transition-opacity hover:opacity-90">${t("save_button")}</button>
          ${wlk ? `<button type="button" class="delete-btn w-full rounded-xl border border-(--color-danger-border) px-4 py-2.5 text-sm font-medium text-(--color-danger-text) hover:bg-(--color-danger-bg)">${t("walk_delete")}</button>` : ""}
        </div>`;
      const endInput = body.querySelector('[name="endedAt"]');
      endInput.value = toLocalInput(new Date(Math.min(Date.now(), maxEnd.getTime())));
      endInput.max = toLocalInput(maxEnd);
      if (startMs) endInput.min = toLocalInput(new Date(startMs));
      endInput.addEventListener("input", () => ctl.markDirty());

      body.querySelector(".save-btn").addEventListener("click", async (e) => {
        if (!endInput.value) return;
        const endedAt = new Date(endInput.value);
        if (startMs && endedAt.getTime() > startMs + 16 * 3600000) {
          showToast(t("walk_stale_range"), { type: "error" });
          return;
        }
        await doWrite(e.target, async () => {
          await api.post("/api/walks/finish", { endedAt: endedAt.toISOString() });
          await store.refreshAfterWrite();
          showToast(t("walk_finished_toast"), { type: "success" });
          ctl.close();
        }).catch(() => {});
      });

      body.querySelector(".delete-btn")?.addEventListener("click", async () => {
        const ok = await confirmDialog({
          title: t("walk_stale_title"),
          message: t("delete_confirm_message"),
          confirmLabel: t("delete_button"),
          danger: true,
        });
        if (!ok) return;
        await doWrite(null, async () => {
          await api.del(`/api/entries/walk/${wlk.walkId}`);
          await store.refreshAfterWrite();
          showToast(t("walk_deleted"), { type: "success" });
          ctl.close();
        }).catch(() => {});
      });
    },
  });
}

// Steppers clamp with a warning toast (§5.2 limits).
function wireSteppersWithWarn(root) {
  wireSteppers(root, (min, max) => showToast(t("value_clamped", min, max), { type: "info" }));
}

