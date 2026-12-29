// Undo (D3, §5.9): a 10 s "Отменить" toast after every successful log,
// start and finish, switchable off in Settings. Only the latest action can
// be undone; a new action replaces the toast; it disappears on child
// switch or logout. Reverts go through the normal routes, so they are
// logged and conflict-handled like any write.
import * as api from "./api.js";
import * as store from "./store.js";
import { showToast } from "./toast.js";
import { t } from "./i18n.js";
import * as clientlog from "./clientlog.js";

const UNDO_MS = 10000;
let current = null; // {dismiss, child, user}

export function clearUndo() {
  if (current) current.dismiss();
  current = null;
}

/** offerUndo(label, run) — run is the async revert closure built by the
 *  screen that performed the action. With undo off, a plain confirmation
 *  toast is shown instead (§5.9). */
export function offerUndo(label, run) {
  clearUndo();
  if (!store.undoEnabled()) {
    showToast(label, { type: "success" });
    return;
  }
  const child = api.getChild();
  const user = store.getSession()?.user?.username;
  const dismiss = showToast(label, {
    type: "success",
    actionLabel: t("undo_button"),
    duration: UNDO_MS,
    onAction: async () => {
      current = null;
      clientlog.log("undo", { child });
      try {
        await run();
        await store.refreshAfterWrite();
      } catch (err) {
        showToast(err?.message || t("undo_failed"), { type: "error" });
        await store.refreshAfterWrite();
      }
    },
  });
  current = { dismiss, child, user };
}

store.on("child", clearUndo);

// --- revert builders (§5.9 table) ---

/** Log/start revert: delete the entry just created. */
export function revertDelete(kind, id) {
  return () => api.del(`/api/entries/${kind}/${id}`);
}

/** Finish-feeding revert: delete the closed entry, re-create it open with
 *  its original start fields. If the re-create fails (e.g. a duplicate
 *  guard), the closed entry is re-logged as it was and the error surfaces
 *  (S-70). The new entry gets a new id and loggedBy = current user. */
export function revertFinishFeeding(closed, startFields) {
  return async () => {
    await api.del(`/api/entries/feeding/${closed.feedingId}`);
    try {
      await api.post("/api/feedings/start", startFields);
    } catch (err) {
      await api.post("/api/feedings", fullFeedingEntry(closed)).catch(() => {});
      throw err;
    }
  };
}

/** Finish-sleep revert: same shape; restoring the closed sleep means
 *  start + finish with its original end (there is no instant sleep log). */
export function revertFinishSleep(closed, startFields) {
  return async () => {
    await api.del(`/api/entries/sleep/${closed.sleepId}`);
    try {
      await api.post("/api/sleeps/start", startFields);
      await api.post("/api/sleeps/finish", {
        endedAt: closed.endedAt,
        ...(closed.wakeups != null ? { wakeups: closed.wakeups } : {}),
      });
    } catch (err) {
      // Best-effort restore of the closed entry: start it and finish with
      // the original end; if even that fails the state refetch shows truth.
      try {
        await api.post("/api/sleeps/start", { ...startFields, startedAt: closed.startedAt });
        await api.post("/api/sleeps/finish", { endedAt: closed.endedAt });
      } catch {
        /* surfaced via the state refetch */
      }
      throw err;
    }
  };
}

/** Finish-walk revert: delete the closed walk, re-open it at its original
 *  start, then close it at its original end. */
export function revertFinishWalk(closed) {
  return async () => {
    await api.del(`/api/entries/walk/${closed.walkId}`);
    await api.post("/api/walks/start", { startedAt: closed.startedAt });
    await api.post("/api/walks/finish", { endedAt: closed.endedAt });
  };
}

function fullFeedingEntry(f) {
  const entry = { type: f.type, startedAt: f.startedAt };
  if (f.endedAt) entry.endedAt = f.endedAt;
  if (f.breastSide) entry.breastSide = f.breastSide;
  if (f.leftMinutes != null) entry.leftMinutes = f.leftMinutes;
  if (f.rightMinutes != null) entry.rightMinutes = f.rightMinutes;
  if (f.eatenMl != null) entry.eatenMl = f.eatenMl;
  if (f.offeredMl != null) entry.offeredMl = f.offeredMl;
  if (f.formulaName) entry.formulaName = f.formulaName;
  if (f.foods?.length) entry.foods = f.foods;
  if (f.note) entry.note = f.note;
  return entry;
}
