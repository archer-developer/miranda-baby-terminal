// Login page wiring (spec Path A, S-58, S-74): biometric primary, password
// secondary, last method remembered. The initial collapsed layout is
// applied by the inline pre-paint script in login.html; this module wires
// what happens after (clicks, submit) and maps the relay's error codes.
import { t } from "./i18n.js";
import { isSupported, loginWithPasskey, loginWithPassword, rememberPasswordLogin } from "./webauthn.js";

const errorEl = document.getElementById("login-error");
const biometricBtn = document.getElementById("biometric-login");
const passwordForm = document.getElementById("password-form");
const passwordSection = document.getElementById("password-section");
const passwordDivider = document.getElementById("password-divider");
const passwordToggle = document.getElementById("password-toggle-link");
const submitBtn = document.getElementById("login-submit");

function showError(text) {
  errorEl.textContent = text;
  errorEl.classList.remove("hidden");
}

function hideError() {
  errorEl.classList.add("hidden");
}

function errorMessage(err) {
  switch (err?.code) {
    case "INVALID_CREDENTIALS":
      return t("login_error");
    case "RATE_LIMITED": {
      // S-74: N = Retry-After rounded up to minutes, in the UI language.
      const mins = Math.max(1, Math.ceil((err.retryAfter || 0) / 60));
      return t("login_rate_limited", mins);
    }
    case "AUTH_UNAVAILABLE":
      return t("login_unavailable");
    case "PASSKEY_FAILED":
      return t("login_biometric_error");
    default:
      return err?.status === 502 ? t("login_unavailable") : t("login_error");
  }
}

if (passwordForm) {
  passwordForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    hideError();
    const username = document.getElementById("username").value.trim();
    const password = document.getElementById("password").value;
    if (!username || !password) return;
    rememberPasswordLogin();
    submitBtn.disabled = true;
    try {
      await loginWithPassword(username, password);
      location.href = "/";
    } catch (err) {
      showError(errorMessage(err));
      submitBtn.disabled = false;
    }
  });
}

if (biometricBtn && isSupported()) {
  biometricBtn.hidden = false;

  if (passwordToggle) {
    passwordToggle.addEventListener("click", () => {
      passwordSection.hidden = false;
      if (passwordDivider) passwordDivider.hidden = false;
      passwordToggle.hidden = true;
      document.getElementById("username")?.focus();
    });
  }

  biometricBtn.addEventListener("click", async () => {
    hideError();
    biometricBtn.disabled = true;
    try {
      await loginWithPasskeyRetryingStaleRequest();
      location.href = "/";
    } catch (err) {
      showError(errorMessage(err));
      biometricBtn.disabled = false;
    }
  });
}

// Some Android/Chrome builds leave a WebAuthn request "stuck pending" from
// an earlier ceremony, making the next get() reject instantly before the
// OS picker opens. A near-instant failure (<800 ms — a deliberate Cancel
// takes longer) gets one automatic retry; Miranda's login.js workaround.
async function loginWithPasskeyRetryingStaleRequest() {
  const start = performance.now();
  try {
    return await loginWithPasskey();
  } catch (err) {
    if (performance.now() - start > 800) throw err;
    return await loginWithPasskey();
  }
}
