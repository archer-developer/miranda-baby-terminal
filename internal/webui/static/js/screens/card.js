// Medical card screen (P5, §5.6, §7.4): read-only collapsible sections —
// vitals (latest + weight/height growth charts with collapsed history),
// upcoming planned actions
// (overdue first, highlighted), vaccinations, labs, recommendations, and
// allergies/diagnoses/medications only when non-empty. Per-section fetch
// failures render inline without sinking the rest. Medical content is
// shown exactly as stored, untranslated (§7.8); only labels are localized.
import * as store from "../store.js";
import { esc } from "../form.js";
import { t } from "../i18n.js";
import * as clientlog from "../clientlog.js";

let container = null;
let data = null;
let unsubs = [];

export function mount(el) {
  container = el;
  data = store.get("medcard") || null;
  render();
  unsubs = [
    store.on("update:medcard", (d) => {
      data = d;
      render();
    }),
    store.on("child", () => {
      data = store.get("medcard") || null;
      render();
    }),
  ];
  window.addEventListener("baby:lang", render);
}

export function unmount() {
  for (const u of unsubs) u();
  unsubs = [];
  window.removeEventListener("baby:lang", render);
  container = null;
}

function render() {
  if (!container) return;
  if (!data) {
    container.innerHTML = `
      <div class="flex flex-col gap-3 p-4">
        <div class="skeleton h-24 animate-shimmer"></div>
        <div class="skeleton h-24 animate-shimmer"></div>
        <div class="skeleton h-24 animate-shimmer"></div>
      </div>`;
    return;
  }

  const profile = data.profile || null;
  const actions = data.plannedActions?.actions || [];
  const errs = data.errors || {};
  const profileErr = errs.profile ? errNote(errs.profile.code) : "";
  const plannedErr = errs.plannedActions ? errNote(errs.plannedActions.code) : "";
  const vitalsErr = errs.vitalSigns ? errNote(errs.vitalSigns.code) : "";

  const sections = [
    section(t("card_vitals"), vitalsContent(profile, profileErr, vitalsErr), true),
    section(t("card_upcoming"), upcomingContent(actions, plannedErr), true),
    section(t("card_vaccinations"), vaccinationsContent(profile, profileErr)),
    section(t("card_labs"), labsContent(profile, profileErr)),
    section(t("card_recommendations"), recommendationsContent(profile, actions, profileErr, plannedErr)),
  ];
  // §5.6 item 6: shown only when non-empty.
  if (profile?.allergies?.length) sections.push(section(t("card_allergies"), allergiesContent(profile.allergies)));
  const diagnoses = [...(profile?.activeDiagnoses || []), ...(profile?.chronicConditions || [])];
  if (diagnoses.length) sections.push(section(t("card_diagnoses"), diagnosesContent(diagnoses)));
  if (profile?.activeMedications?.length) sections.push(section(t("card_medications"), medicationsContent(profile.activeMedications)));

  container.innerHTML = `<div class="mx-auto flex max-w-2xl flex-col gap-3 p-4">${sections.join("")}</div>`;
  for (const el of container.querySelectorAll("details")) {
    el.addEventListener("toggle", () => {
      if (el.open) clientlog.log("card_section_open", { section: el.dataset.section });
    });
  }
}

function section(title, content, open = false) {
  return `
    <details data-section="${esc(title)}" ${open ? "open" : ""} class="group rounded-2xl border border-(--color-border) bg-(--color-surface)/70">
      <summary class="flex min-h-12 cursor-pointer list-none items-center justify-between gap-2 px-4 py-3 text-sm font-semibold text-(--color-text) marker:hidden">
        ${esc(title)}
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class="h-4 w-4 shrink-0 text-(--color-text-faint) transition-transform group-open:rotate-180" aria-hidden="true"><polyline points="6 9 12 15 18 9"/></svg>
      </summary>
      <div class="border-t border-(--color-border) px-4 py-3">${content}</div>
    </details>`;
}

function empty() {
  return `<p class="py-2 text-sm text-(--color-text-faint)">${t("card_empty")}</p>`;
}

function errNote(code) {
  return `<p class="mb-2 rounded-lg bg-(--color-danger-bg) px-3 py-2 text-xs font-medium text-(--color-danger-text)">${t("card_error", esc(code || "UNKNOWN"))}</p>`;
}

function rowList(rows) {
  if (!rows.length) return empty();
  return `<div class="divide-y divide-(--color-border)/60">${rows.join("")}</div>`;
}

// --- 1. vitals ---

function vitalsContent(profile, profileErr, vitalsErr) {
  let html = profileErr;
  const latest = profile?.latestVitalSigns || [];
  if (latest.length) {
    html += `<p class="mb-1 text-xs font-medium text-(--color-text-muted)">${t("card_latest")}</p>`;
    html += rowList(latest.map((v) => `
      <div class="flex items-baseline justify-between gap-3 py-2 text-sm">
        <span class="min-w-0 truncate text-(--color-text)">${esc(v.name)}</span>
        <span class="shrink-0 text-right">
          <span class="font-semibold text-(--color-text)">${esc(v.value)}</span>
          ${v.date ? `<span class="ml-2 text-xs text-(--color-text-faint)">${esc(v.date)}</span>` : ""}
        </span>
      </div>`));
  } else if (!profileErr) {
    html += empty();
  }
  html += vitalsErr;
  html += historyDisclosure("weight", t("card_history_weight"), data.vitalSigns?.weight?.entries);
  html += historyDisclosure("height", t("card_history_height"), data.vitalSigns?.height?.entries);
  return html;
}

// Growth charts (owner decision 2026-12-13): weight and height are shown
// as line+dots trends, with the raw history table kept but collapsed
// underneath. Plotting normalizes units (г→kg, см→cm); the table below
// keeps the stored values and units verbatim (§7.8).
const CHART_UNITS = {
  weight: { unit: "unit.kg", convert: { kg: 1, кг: 1, g: 0.001, г: 0.001 } },
  height: { unit: "unit.cm", convert: { cm: 1, см: 1 } },
};

// "2026-12-01" or "2026-12-01 14:30" — parsed as wall time so the child's
// calendar date never shifts with the browser zone.
function parseMeasuredAt(s) {
  const m = /^(\d{4})-(\d{2})-(\d{2})(?:[ T](\d{2}):(\d{2}))?/.exec(s || "");
  if (!m) return null;
  return new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]), Number(m[4] || 0), Number(m[5] || 0));
}

function chartPoints(kind, entries) {
  const conv = CHART_UNITS[kind]?.convert;
  if (!conv) return [];
  const pts = [];
  for (const e of entries || []) {
    const factor = conv[String(e.unit || "").toLowerCase()];
    const at = parseMeasuredAt(e.measuredAt);
    if (factor == null || typeof e.value !== "number" || !at) continue;
    pts.push({ at, value: e.value * factor });
  }
  pts.sort((a, b) => a.at - b.at);
  return pts;
}

// A 1/2/2.5/5 × 10^k step covering the range in ~3-5 gridlines.
function niceStep(range) {
  const raw = range / 3;
  const mag = Math.pow(10, Math.floor(Math.log10(raw)));
  for (const m of [1, 2, 2.5, 5, 10]) if (m * mag >= raw) return m * mag;
  return 10 * mag;
}

function fmtChartValue(v) {
  return String(Number(v.toFixed(3)));
}

function growthChart(kind, title, entries) {
  const pts = chartPoints(kind, entries);
  if (!pts.length) return "";
  const unitLabel = t(CHART_UNITS[kind].unit);
  const W = 400, H = 190, L = 38, R = 14, T = 16, B = 26;
  const plotW = W - L - R, plotH = H - T - B;

  let vMin = Math.min(...pts.map((p) => p.value));
  let vMax = Math.max(...pts.map((p) => p.value));
  if (vMin === vMax) { vMin -= 1; vMax += 1; }
  const step = niceStep(vMax - vMin);
  const yMin = Math.floor(vMin / step) * step;
  const yMax = Math.ceil(vMax / step) * step;
  const y = (v) => T + plotH - ((v - yMin) / (yMax - yMin)) * plotH;
  // Enough decimals to render the step exactly (2.5 needs one, 0.25 two).
  let decimals = 0;
  while (decimals < 4 && Number(step.toFixed(decimals)) !== step) decimals++;

  const t0 = pts[0].at.getTime();
  const t1 = pts[pts.length - 1].at.getTime();
  const x = (at) => t1 === t0 ? L + plotW / 2 : L + ((at.getTime() - t0) / (t1 - t0)) * plotW;
  const ddmm = (d) => `${String(d.getDate()).padStart(2, "0")}.${String(d.getMonth() + 1).padStart(2, "0")}`;

  let grid = "";
  for (let v = yMin; v <= yMax + step / 2; v += step) {
    const gy = y(v);
    grid += `<line x1="${L}" y1="${gy}" x2="${W - R}" y2="${gy}" stroke="var(--color-border)" stroke-width="1" vector-effect="non-scaling-stroke"/>`;
    grid += `<text x="${L - 6}" y="${gy + 3.5}" text-anchor="end" font-size="10" fill="var(--color-text-faint)">${Number(v.toFixed(decimals))}</text>`;
  }

  let xLabels = "";
  const xTicks = t1 === t0 ? [new Date(t0)] : [0, 1, 2, 3].map((i) => new Date(t0 + ((t1 - t0) * i) / 3));
  xTicks.forEach((d, i) => {
    const anchor = t1 === t0 ? "middle" : i === 0 ? "start" : i === xTicks.length - 1 ? "end" : "middle";
    const tx = t1 === t0 ? L + plotW / 2 : i === 0 ? L : i === xTicks.length - 1 ? W - R : x(d);
    xLabels += `<text x="${tx}" y="${H - 8}" text-anchor="${anchor}" font-size="10" fill="var(--color-text-faint)">${ddmm(d)}</text>`;
  });

  const coords = pts.map((p) => [x(p.at), y(p.value)]);
  const line = pts.length > 1 && t1 !== t0
    ? `<polyline points="${coords.map(([cx, cy]) => `${cx},${cy}`).join(" ")}" fill="none" stroke="var(--color-accent-emphasis)" stroke-width="2" stroke-linejoin="round" stroke-linecap="round" vector-effect="non-scaling-stroke"/>`
    : "";
  const dots = coords.map(([cx, cy]) => `<circle cx="${cx}" cy="${cy}" r="3" fill="var(--color-accent-emphasis)"/>`).join("");
  const [lx, ly] = coords[coords.length - 1];
  const lastLabelY = Math.max(12, ly - 9);
  const lastLabel = `<text x="${lx}" y="${lastLabelY}" text-anchor="end" font-size="11" font-weight="600" fill="var(--color-text)">${fmtChartValue(pts[pts.length - 1].value)} ${esc(unitLabel)}</text>`;

  const aria = `${esc(title)}: ${fmtChartValue(pts[pts.length - 1].value)} ${esc(unitLabel)}, ${ddmm(pts[pts.length - 1].at)}`;
  return `
    <div class="mb-1 mt-3 flex items-baseline justify-between gap-2">
      <p class="text-xs font-medium text-(--color-text-muted)">${esc(title)}</p>
      <p class="text-[11px] text-(--color-text-faint)">${esc(unitLabel)}</p>
    </div>
    <div class="mx-auto w-full max-w-md">
      <svg viewBox="0 0 ${W} ${H}" class="w-full" role="img" aria-label="${aria}">${grid}${xLabels}${line}${dots}${lastLabel}</svg>
    </div>`;
}

function historyDisclosure(kind, title, entries) {
  if (!entries?.length) return "";
  const chart = growthChart(kind, title, entries);
  if (!chart) return historyTable(title, entries); // nothing plottable — keep the list visible
  return chart + `
    <details data-section="${esc(title)} records" class="group">
      <summary class="flex min-h-8 cursor-pointer list-none items-center gap-1.5 py-1.5 text-xs font-medium text-(--color-text-muted) marker:hidden">
        ${t("card_history_records", entries.length)}
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class="h-3.5 w-3.5 shrink-0 text-(--color-text-faint) transition-transform group-open:rotate-180" aria-hidden="true"><polyline points="6 9 12 15 18 9"/></svg>
      </summary>
      ${historyTable("", entries)}
    </details>`;
}

function historyTable(title, entries) {
  if (!entries?.length) return "";
  const rows = entries.map((e) => `
    <tr class="border-t border-(--color-border)/60">
      <td class="py-1.5 pr-3 text-xs text-(--color-text-faint)">${esc(e.measuredAt)}</td>
      <td class="py-1.5 pr-3 text-sm font-medium tabular-nums text-(--color-text)">${esc(e.value)} ${esc(e.unit)}</td>
      <td class="py-1.5 text-xs text-(--color-text-muted)">${esc(e.note || (e.source === "self_reported" ? t("card_self_reported") : e.documentId ? t("card_from_document") : ""))}</td>
    </tr>`).join("");
  return `
    ${title ? `<p class="mb-1 mt-3 text-xs font-medium text-(--color-text-muted)">${esc(title)}</p>` : ""}
    <div class="overflow-x-auto">
      <table class="w-full text-left"><tbody>${rows}</tbody></table>
    </div>`;
}

// --- 2. upcoming ---

function sortedActions(actions) {
  return [...actions].sort((a, b) => {
    if (!!a.overdue !== !!b.overdue) return a.overdue ? -1 : 1;
    const da = a.dueDateFrom || "9999";
    const db = b.dueDateFrom || "9999";
    return da < db ? -1 : da > db ? 1 : 0;
  });
}

function actionRow(a) {
  const due = a.dueDateFrom
    ? a.dueDateTo && a.dueDateTo !== a.dueDateFrom
      ? t("card_due_range", esc(a.dueDateFrom), esc(a.dueDateTo))
      : t("card_due", esc(a.dueDateFrom))
    : "";
  return `
    <div class="py-2.5 ${a.overdue ? "rounded-lg border border-(--color-danger-border) bg-(--color-danger-bg) px-3 my-1" : ""}">
      <div class="flex items-start justify-between gap-2">
        <p class="min-w-0 text-sm font-medium text-(--color-text)">${esc(a.description)}</p>
        ${a.overdue ? `<span class="shrink-0 rounded-full bg-(--color-danger-icon)/15 px-2 py-0.5 text-[10px] font-semibold text-(--color-danger-text)">${t("card_overdue")}</span>` : ""}
      </div>
      <p class="mt-0.5 text-xs text-(--color-text-faint)">
        ${esc(plannedLabel(a.type))}${due ? " · " + due : ""}
      </p>
    </div>`;
}

function plannedLabel(type) {
  const label = t("planned.type." + type);
  return label === "planned.type." + type ? type : label;
}

function upcomingContent(actions, plannedErr) {
  if (plannedErr) return plannedErr + (actions.length ? "" : empty());
  const pending = sortedActions(actions.filter((a) => a.status === "pending"));
  return pending.length ? `<div class="divide-y divide-(--color-border)/60">${pending.map(actionRow).join("")}</div>` : empty();
}

// --- 3. vaccinations ---

function vaccinationsContent(profile, profileErr) {
  if (profileErr) return profileErr;
  const v = [...(profile?.vaccinations || [])].sort((a, b) => (b.performedAt || "").localeCompare(a.performedAt || ""));
  return rowList(v.map((x) => `
    <div class="flex items-baseline justify-between gap-3 py-2 text-sm">
      <span class="min-w-0 text-(--color-text)">${esc(x.name)}</span>
      ${x.performedAt ? `<span class="shrink-0 text-xs text-(--color-text-faint)">${esc(x.performedAt)}</span>` : ""}
    </div>`));
}

// --- 4. labs ---

function labsContent(profile, profileErr) {
  if (profileErr) return profileErr;
  const labs = profile?.latestLabResults || [];
  return rowList(labs.map((l) => {
    const value = l.qualitativeValue ? esc(l.qualitativeValue) : `${esc(l.value)} ${esc(l.unit)}`;
    const name = l.specimen ? `${esc(l.name)} (${esc(l.specimen)})` : esc(l.name);
    return `
      <div class="py-2 text-sm">
        <div class="flex items-baseline justify-between gap-3">
          <span class="min-w-0 truncate text-(--color-text)">${name}</span>
          <span class="shrink-0 font-semibold tabular-nums text-(--color-text)">${value}</span>
        </div>
        <p class="mt-0.5 text-xs text-(--color-text-faint)">${l.date ? esc(l.date) : ""}${l.documentSource ? " · " + esc(l.documentSource) : ""}</p>
      </div>`;
  }));
}

// --- 5. recommendations ---

function recommendationsContent(profile, actions, profileErr, plannedErr) {
  let html = "";
  const guidance = profile?.nutritionGuidance;
  if (profileErr) html += profileErr;
  const notes = (items, title) => {
    if (!items?.length) return "";
    return `<p class="mb-1 mt-2 text-xs font-medium text-(--color-text-muted)">${title}</p>` +
      items.map((n) => `
        <div class="py-1.5 text-sm">
          <p class="text-(--color-text)">${esc(n.text)}</p>
          ${n.reason ? `<p class="text-xs text-(--color-text-faint)">${esc(n.reason)}</p>` : ""}
        </div>`).join("");
  };
  html += notes(guidance?.restrictions, t("card_restrictions"));
  html += notes(guidance?.recommendations, t("card_guidance"));
  if (plannedErr) html += plannedErr;
  const nonVacc = sortedActions(actions.filter((a) => a.status === "pending" && a.type !== "vaccination"));
  if (nonVacc.length) html += `<div class="mt-2 divide-y divide-(--color-border)/60">${nonVacc.map(actionRow).join("")}</div>`;
  return html || empty();
}

// --- 6. allergies / diagnoses / medications ---

function allergiesContent(allergies) {
  return rowList(allergies.map((a) => `
    <div class="py-2 text-sm">
      <span class="font-medium text-(--color-text)">${esc(a.substance)}</span>
      ${a.reaction ? `<span class="ml-2 text-(--color-text-muted)">${esc(a.reaction)}</span>` : ""}
    </div>`));
}

function diagnosesContent(diagnoses) {
  return rowList(diagnoses.map((d) => `
    <div class="flex items-baseline justify-between gap-3 py-2 text-sm">
      <span class="min-w-0 text-(--color-text)">${esc(d.name)}${d.code ? ` <span class="text-xs text-(--color-text-faint)">(${esc(d.code)})</span>` : ""}</span>
      ${d.overdue ? `<span class="shrink-0 rounded-full bg-(--color-warning-bg)/10 px-2 py-0.5 text-[10px] font-medium text-(--color-warning-text)">${t("card_overdue")}</span>` : ""}
    </div>`));
}

function medicationsContent(meds) {
  return rowList(meds.map((m) => `
    <div class="py-2 text-sm">
      <span class="font-medium text-(--color-text)">${esc(m.name)}</span>
      ${m.dose ? `<span class="ml-2 text-(--color-text-muted)">${esc(m.dose)}</span>` : ""}
      ${m.frequency ? `<p class="text-xs text-(--color-text-faint)">${esc(m.frequency)}</p>` : ""}
    </div>`));
}
