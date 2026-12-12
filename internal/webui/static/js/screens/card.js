// Medical card screen (P5, §5.6, §7.4): read-only collapsible sections —
// vitals (latest + weight/height history), upcoming planned actions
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
  html += historyTable(t("card_history_weight"), data.vitalSigns?.weight?.entries);
  html += historyTable(t("card_history_height"), data.vitalSigns?.height?.entries);
  return html;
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
    <p class="mb-1 mt-3 text-xs font-medium text-(--color-text-muted)">${esc(title)}</p>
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
