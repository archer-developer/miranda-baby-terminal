// Baby album screen: square thumbnails four to a row and an "add photo"
// button that uploads from the phone gallery. Tapping a thumbnail opens the
// photo full screen with a close button. Every image is fetched through the
// terminal's authenticated /api/photos routes (session cookie) — there are
// no direct file links, so the storage can later move to a NAS unseen.
import * as api from "../api.js";
import * as store from "../store.js";
import { icon } from "../icons.js";
import { showToast } from "../toast.js";
import { confirmDialog } from "../dialog.js";
import { t } from "../i18n.js";
import * as clientlog from "../clientlog.js";

let container = null;
let data = null;
let unsubs = [];
let uploading = null; // {done, total, previews} while a batch is in flight
let viewer = null; // {root, onKey, opener}
let uploadSeq = 0;

export function mount(el) {
  container = el;
  data = store.get("album") || null;
  render();
  unsubs = [
    store.on("update:album", (d) => {
      data = d;
      render();
    }),
    store.on("child", () => {
      closeViewer();
      data = store.get("album") || null;
      render();
    }),
  ];
  window.addEventListener("baby:lang", render);
}

export function unmount() {
  for (const u of unsubs) u();
  unsubs = [];
  window.removeEventListener("baby:lang", render);
  closeViewer();
  container = null;
}

function photoUrl(id, kind) {
  return `/api/photos/${encodeURIComponent(id)}/${kind}?child=${encodeURIComponent(api.getChild())}`;
}

function render() {
  if (!container) return;
  const busy = uploading !== null;

  // The first tile of the grid is the "add photo" button; it stays put as
  // photos are added after it and is disabled while a batch uploads.
  const addTile = `
    <button type="button" id="album-add" ${busy ? "disabled" : ""}
            class="flex aspect-square flex-col items-center justify-center gap-1 rounded-sm border-2 border-dashed border-(--color-border-strong) bg-(--color-surface)/40 px-1 text-center text-(--color-text-muted) transition-colors hover:bg-(--color-surface-2) hover:text-(--color-text) disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-(--color-accent)">
      ${icon("plus", "h-8 w-8")}
      <span class="text-[11px] font-medium leading-tight">${t("album_add")}</span>
    </button>
    <input type="file" id="album-input" accept="image/*" multiple class="hidden" />`;

  let tiles = "";
  let hint = "";
  if (!data) {
    tiles = '<div class="skeleton aspect-square animate-shimmer"></div>'.repeat(7);
  } else {
    // Preloader: a tile per photo still on its way (the one in flight
    // spins), showing the local preview straight away.
    if (busy) {
      tiles += uploading.previews
        .slice(uploading.done)
        .map(
          (src, i) => `
        <div class="relative block aspect-square overflow-hidden bg-(--color-surface-2)" role="status" aria-label="${t("album_uploading", uploading.done + i + 1, uploading.total)}">
          <img data-preview src="${src}" alt="" class="h-full w-full object-cover opacity-50" />
          <span class="absolute inset-0 flex items-center justify-center text-(--color-text)">
            ${i === 0 ? icon("refresh", "h-6 w-6 animate-spin-slow") : ""}
          </span>
        </div>`,
        )
        .join("");
    }
    tiles += data.photos
      .map(
        (p) => `
        <button type="button" data-photo="${p.id}" aria-label="${t("album_open_photo")}"
                class="relative block aspect-square overflow-hidden bg-(--color-surface-2) focus-visible:outline-2 focus-visible:outline-(--color-accent)">
          <img src="${photoUrl(p.id, "thumb")}" alt="${t("album_photo_alt")}" loading="lazy" decoding="async"
               class="h-full w-full object-cover" />
        </button>`,
      )
      .join("");
    if (data.photos.length === 0 && !busy) {
      hint = `
      <div class="flex flex-col items-center gap-2 px-8 py-10 text-center">
        <h2 class="text-base font-semibold text-(--color-text)">${t("album_empty")}</h2>
        <p class="text-sm text-(--color-text-muted)">${t("album_empty_hint")}</p>
      </div>`;
    }
  }

  container.innerHTML = `
    <div class="mx-auto max-w-2xl">
      <div class="grid grid-cols-4 gap-0.5 px-0.5 pt-4">${addTile}${tiles}</div>
      ${hint}
    </div>`;

  // A format the browser cannot preview (HEIC outside Safari): leave the grey tile.
  for (const img of container.querySelectorAll("img[data-preview]")) {
    img.addEventListener("error", () => img.remove());
  }

  const input = container.querySelector("#album-input");
  container.querySelector("#album-add").addEventListener("click", () => input.click());
  input.addEventListener("change", () => {
    const files = [...input.files];
    if (files.length) upload(files);
  });
  for (const tile of container.querySelectorAll("[data-photo]")) {
    tile.addEventListener("click", () => openViewer(tile.dataset.photo, tile));
  }
}

// iPhone Live Photos and "high efficiency" shots arrive as the still frame —
// normally already a JPEG (Safari converts HEIC for image/* inputs). If a
// browser still hands over raw HEIC, let it decode and re-encode to JPEG
// here, since the backend reads only JPEG and PNG. The Live Photo's motion
// part is not available to a web form and is not stored.
async function normalize(file) {
  const heic = /^image\/hei[cf]/i.test(file.type) || /\.hei[cf]$/i.test(file.name);
  if (!heic) return file;
  const bitmap = await createImageBitmap(file);
  const canvas = document.createElement("canvas");
  canvas.width = bitmap.width;
  canvas.height = bitmap.height;
  canvas.getContext("2d").drawImage(bitmap, 0, 0);
  bitmap.close?.();
  const blob = await new Promise((resolve) => canvas.toBlob(resolve, "image/jpeg", 0.92));
  if (!blob) throw new Error("heic conversion failed");
  return new File([blob], file.name.replace(/\.hei[cf]$/i, "") + ".jpg", { type: "image/jpeg" });
}

const UPLOAD_ERRORS = {
  TOO_LARGE: "album_too_large",
  UNSUPPORTED_TYPE: "album_unsupported",
  BAD_IMAGE: "album_unsupported",
};

async function upload(files) {
  if (uploading) return;
  const previews = files.map((f) => URL.createObjectURL(f));
  uploading = { done: 0, total: files.length, previews };
  render();
  let failed = 0;
  // api.post binds the *current* child on every request: stop the batch if
  // the user switches child, or the rest would land in the other album.
  const batchChild = api.getChild();
  for (const file of files) {
    if (api.getChild() !== batchChild) {
      failed++;
      break;
    }
    try {
      let ready = file;
      try {
        ready = await normalize(file);
      } catch {
        throw Object.assign(new Error("unsupported"), { code: "UNSUPPORTED_TYPE" });
      }
      const form = new FormData();
      form.append("photo", ready, ready.name);
      await api.post("/api/photos", form, { key: `photo-upload-${++uploadSeq}` });
      clientlog.log("album_upload", { bytes: file.size });
    } catch (err) {
      failed++;
      clientlog.log("album_upload_failed", { code: err.code, bytes: file.size });
      showToast(t(UPLOAD_ERRORS[err.code] || "album_upload_failed"), { type: "error" });
    }
    uploading.done++;
    await store.refresh("album").catch(() => {}); // the new thumbnail shows up at once
  }
  uploading = null;
  previews.forEach((u) => URL.revokeObjectURL(u));
  render();
  if (failed === 0) showToast(t("album_uploaded"), { type: "success" });
}

// --- full-screen viewer ---

function openViewer(id, opener) {
  closeViewer();
  clientlog.log("album_open", { id });
  const root = document.createElement("div");
  root.className = "fixed inset-0 z-[55] flex items-center justify-center bg-black";
  root.setAttribute("role", "dialog");
  root.setAttribute("aria-modal", "true");
  root.setAttribute("aria-label", t("album_photo_alt"));
  // The cached thumbnail shows instantly underneath while the original loads.
  root.innerHTML = `
    <img src="${photoUrl(id, "thumb")}" alt="" class="absolute inset-0 h-full w-full object-contain blur-sm" aria-hidden="true" />
    <img id="viewer-full" src="${photoUrl(id, "image")}" alt="${t("album_photo_alt")}"
         class="absolute inset-0 h-full w-full object-contain opacity-0 transition-opacity duration-200" />
    <button type="button" id="viewer-close" aria-label="${t("close_button")}"
            class="absolute right-3 top-[calc(12px+env(safe-area-inset-top))] inline-flex h-11 w-11 items-center justify-center rounded-full bg-black/60 text-white backdrop-blur focus-visible:outline-2 focus-visible:outline-white">
      ${icon("close", "h-6 w-6")}
    </button>
    <button type="button" id="viewer-delete" aria-label="${t("album_delete")}"
            class="absolute bottom-[calc(16px+env(safe-area-inset-bottom))] right-3 inline-flex h-11 w-11 items-center justify-center rounded-full bg-black/60 text-white backdrop-blur focus-visible:outline-2 focus-visible:outline-white">
      ${icon("trash", "h-5 w-5")}
    </button>`;
  document.body.appendChild(root);

  const full = root.querySelector("#viewer-full");
  full.addEventListener("load", () => full.classList.replace("opacity-0", "opacity-100"));
  const onKey = (e) => {
    // A confirm dialog open on top owns Escape.
    if (e.key === "Escape" && !document.getElementById("dialog-root").childElementCount) closeViewer();
  };
  document.addEventListener("keydown", onKey);
  root.querySelector("#viewer-close").addEventListener("click", closeViewer);
  root.querySelector("#viewer-delete").addEventListener("click", () => deletePhoto(id));
  root.querySelector("#viewer-close").focus();
  viewer = { root, onKey, opener };
}

async function deletePhoto(id) {
  const ok = await confirmDialog({
    title: t("album_delete"),
    message: t("album_delete_confirm"),
    confirmLabel: t("album_delete"),
    danger: true,
  });
  if (!ok) return;
  try {
    await api.del(`/api/photos/${encodeURIComponent(id)}`);
    clientlog.log("album_delete", { id });
  } catch (err) {
    // Already gone (deleted on the other phone): just refresh below.
    if (err.status !== 404) {
      clientlog.log("album_delete_failed", { id, code: err.code });
      showToast(t("album_delete_failed"), { type: "error" });
      return;
    }
  }
  closeViewer();
  showToast(t("album_deleted"), { type: "success" });
  await store.refresh("album").catch(() => {});
}

function closeViewer() {
  if (!viewer) return;
  const { root, onKey, opener } = viewer;
  viewer = null;
  document.removeEventListener("keydown", onKey);
  root.remove();
  if (opener?.isConnected) opener.focus({ preventScroll: true });
}
