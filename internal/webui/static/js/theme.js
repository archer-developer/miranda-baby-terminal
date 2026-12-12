// Two-state theme toggle — Miranda's mechanism (spec §7.6): .dark on
// <html>, persisted in localStorage baby-terminal-theme; the first paint
// is handled by the inline pre-paint script in each shell (keep its
// STORAGE_KEY and THEME_COLORS in sync with this file by hand).
import { icon } from "./icons.js";
import { t } from "./i18n.js";

const STORAGE_KEY = "baby-terminal-theme";
const THEME_COLORS = { light: "#f8fafc", dark: "#0f172a" };

function isDark() {
  return document.documentElement.classList.contains("dark");
}

function syncThemeColorMeta(theme) {
  const meta = document.getElementById("theme-color-meta");
  if (meta) meta.content = THEME_COLORS[theme];
}

function syncButton(button) {
  if (!button) return;
  const dark = isDark();
  button.innerHTML = icon(dark ? "sun" : "moon", "h-5 w-5");
  const label = dark ? t("theme_toggle_light") : t("theme_toggle_dark");
  button.setAttribute("aria-label", label);
  button.title = label;
}

export function applyTheme(theme) {
  document.documentElement.classList.toggle("dark", theme === "dark");
  syncThemeColorMeta(theme);
  try {
    localStorage.setItem(STORAGE_KEY, theme);
  } catch {
    /* restricted storage: the toggle still works for this page load */
  }
  window.dispatchEvent(new CustomEvent("baby:theme", { detail: theme }));
}

export function currentTheme() {
  return isDark() ? "dark" : "light";
}

/** Wire a toggle button (header or Settings); no-ops when absent. */
export function init(button) {
  syncThemeColorMeta(currentTheme());
  syncButton(button);
  if (!button) return;
  button.addEventListener("click", () => {
    applyTheme(isDark() ? "light" : "dark");
    syncButton(button);
  });
  window.addEventListener("baby:theme", () => syncButton(button));
  window.addEventListener("baby:lang", () => syncButton(button));
}
