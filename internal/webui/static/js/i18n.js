// Localization shared by every module: the catalog is injected server-side
// as window.BABY_I18N (internal/i18n, the same files the Go templates use),
// and a language change swaps it in place from /static/i18n/<lang>.json —
// no data reload (spec §7.8, S-67). Dates/times/durations go through Intl
// for the active locale.

let strings = window.BABY_I18N || {};

/** Translate `key`; %d / %s placeholders are filled by `args` in order. */
export function t(key, ...args) {
  let s = strings[key] || key;
  for (const a of args) s = s.replace(/%[ds]/, String(a));
  return s;
}

export function locale() {
  return document.documentElement.lang || "ru";
}

/** Swap the catalog + <html lang> + the cookie; screens re-render on the
 *  "baby:lang" event. Data is never re-fetched for a language change. */
export async function setLanguage(lang) {
  const res = await fetch(`/static/i18n/${lang}.json`, { cache: "no-cache" });
  if (!res.ok) throw new Error(`i18n: ${lang} unavailable`);
  strings = await res.json();
  window.BABY_I18N = strings;
  document.documentElement.lang = lang;
  document.cookie = `baby_terminal_lang=${lang}; path=/; max-age=31536000; SameSite=Lax`;
  window.dispatchEvent(new CustomEvent("baby:lang", { detail: lang }));
}

const timeFmt = () => new Intl.DateTimeFormat(locale(), { hour: "2-digit", minute: "2-digit" });
const dateFmt = () => new Intl.DateTimeFormat(locale(), { day: "numeric", month: "long" });
const dateTimeFmt = () => new Intl.DateTimeFormat(locale(), { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });

export function fmtTime(iso) {
  return timeFmt().format(new Date(iso));
}

export function fmtDate(iso) {
  return dateFmt().format(new Date(iso));
}

export function fmtDateTime(iso) {
  return dateTimeFmt().format(new Date(iso));
}

/** "2 ч 05 мин" / "45 мин" — localized unit strings, not Intl.DurationFormat
 *  (uneven browser support). */
export function fmtMinutes(m) {
  const h = Math.floor(m / 60);
  const min = m % 60;
  if (h === 0) return t("unit.min", min);
  if (min === 0) return t("unit.hour", h);
  return t("duration.hm", h, min);
}

/** Compact age for the header: days → months → years+months. */
export function fmtAge(birthDate) {
  if (!birthDate) return "";
  const birth = new Date(birthDate + "T00:00:00");
  const now = new Date();
  const days = Math.floor((now - birth) / 86400000);
  if (days < 0) return "";
  if (days < 60) return t("age.days", days);
  let months = (now.getFullYear() - birth.getFullYear()) * 12 + (now.getMonth() - birth.getMonth());
  if (now.getDate() < birth.getDate()) months--;
  if (months < 24) return t("age.months", months);
  const years = Math.floor(months / 12);
  const rem = months % 12;
  return rem === 0 ? t("age.years", years) : t("age.yearsMonths", years, rem);
}

/** "последнее: 14:20 (2 ч 05 мин назад)" secondary line. */
export function fmtAgo(iso) {
  const mins = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 60000));
  return t("ago_format", fmtTime(iso), fmtMinutes(mins));
}
