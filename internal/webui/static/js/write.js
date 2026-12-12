// Shared write semantics (§5.5): double-tap disabling, conflict toast +
// state refetch on 409, "couldn't verify" toast on timeout/502 with no
// automatic retry, and the post-write refresh + undo offer (§5.7, §5.9).
import * as store from "./store.js";
import * as undo from "./undo.js";
import { showToast } from "./toast.js";
import { t } from "./i18n.js";

export async function doWrite(btn, fn) {
  if (btn) btn.disabled = true;
  try {
    return await fn();
  } catch (err) {
    if (err.status === 409) {
      showToast(t("conflict_toast"), { type: "info" });
      await store.refresh("state").catch(() => {});
    } else if (err.status === 502 || err.status === 0) {
      showToast(t("write_uncertain_toast"), { type: "error" });
      await store.refresh("state").catch(() => {});
    } else if (err.status !== 403 && err.name !== "AbortError") {
      showToast(err.message || t("write_failed"), { type: "error" });
    }
    throw err;
  } finally {
    if (btn) btn.disabled = false;
  }
}

export async function afterWrite(label, revert) {
  await store.refreshAfterWrite();
  undo.offerUndo(label, revert);
}
