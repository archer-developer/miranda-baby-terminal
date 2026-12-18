// Baby album screen: square thumbnails four to a row and an "add photo"
// button that uploads from the phone gallery. Tapping a thumbnail opens the
// photo full screen with a close button. Every image is fetched through the
// terminal's authenticated /api/photos routes (session cookie) — there are
// no direct file links, so the storage can later move to a NAS unseen.
import * as api from "../api.js";
import * as store from "../store.js";
import { icon } from "../icons.js";
import { showToast } from "../toast.js";
import { t } from "../i18n.js";
import * as clientlog from "../clientlog.js";

let container = null;
let data = null;
let unsubs = [];
let uploading = null; // {done, total} while a batch is in flight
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
  const label = busy ? t("album_uploading", Math.min(uploading.done + 1, uploading.total), uploading.total) : t("album_add");

  const header = `
    <div class="flex items-center justify-end px-4 pt-4">
      <button type="button" id="album-add" ${busy ? "disabled" : ""}
              class="inline-flex min-h-11 items-center gap-2 rounded-xl bg-(--color-accent) px-4 py-2.5 text-sm font-medium text-(--color-on-accent) transition-opacity disabled:opacity-60">
        ${icon("plus", "h-5 w-5")}<span>${label}</span>
      </button>
      <input type="file" id="album-input" accept="image/*" multiple class="hidden" />
    </div>`;

  let body;
  if (!data) {
    body = `<div class="grid grid-cols-4 gap-0.5 p-4">${'<div class="skeleton aspect-square animate-shimmer"></div>'.repeat(8)}</div>`;
  } else if (data.photos.length === 0) {
    body = `
      <div class="flex flex-col items-center gap-3 px-8 py-16 text-center">
        <span class="text-5xl" aria-hidden="true">📸</span>
        <h2 class="text-base font-semibold text-(--color-text)">${t("album_empty")}</h2>
        <p class="text-sm text-(--color-text-muted)">${t("album_empty_hint")}</p>
      </div>`;
  } else {
    const tiles = data.photos
      .map(
        (p) => `
        <button type="button" data-photo="${p.id}" aria-label="${t("album_open_photo")}"
                class="relative block aspect-square overflow-hidden bg-(--color-surface-2) focus-visible:outline-2 focus-visible:outline-(--color-accent)">
          <img src="${photoUrl(p.id, "thumb")}" alt="${t("album_photo_alt")}" loading="lazy" decoding="async"
               class="h-full w-full object-cover" />
        </button>`,
      )
      .join("");
    body = `<div class="grid grid-cols-4 gap-0.5 px-0.5 pt-4">${tiles}</div>`;
  }

  container.innerHTML = `<div class="mx-auto max-w-2xl">${header}${body}</div>`;

  const input = container.querySelector("#album-input");
  container.querySelector("#album-add").addEventListener("click", () => input.click());
  input.addEventListener("change", () => {
    const files = [...input.files];
    input.value = ""; // the same photo can be picked again
    if (files.length) upload(files);
  });
  for (const tile of container.querySelectorAll("[data-photo]")) {
    tile.addEventListener("click", () => openViewer(tile.dataset.photo, tile));
  }
}

const UPLOAD_ERRORS = {
  TOO_LARGE: "album_too_large",
  UNSUPPORTED_TYPE: "album_unsupported",
  BAD_IMAGE: "album_unsupported",
};

async function upload(files) {
  if (uploading) return;
  uploading = { done: 0, total: files.length };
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
    const form = new FormData();
    form.append("photo", file, file.name);
    try {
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
  render();
  if (failed === 0) showToast(t("album_uploaded"), { type: "success" });
}

// --- full-screen viewer ---

function openViewer(id, opener) {
  closeViewer();
  clientlog.log("album_open", { id });
  const root = document.createElement("div");
  root.className = "fixed inset-0 z-[60] flex items-center justify-center bg-black";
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
    </button>`;
  document.body.appendChild(root);

  const full = root.querySelector("#viewer-full");
  full.addEventListener("load", () => full.classList.replace("opacity-0", "opacity-100"));
  const onKey = (e) => {
    if (e.key === "Escape") closeViewer();
  };
  document.addEventListener("keydown", onKey);
  root.querySelector("#viewer-close").addEventListener("click", closeViewer);
  root.querySelector("#viewer-close").focus();
  viewer = { root, onKey, opener };
}

function closeViewer() {
  if (!viewer) return;
  const { root, onKey, opener } = viewer;
  viewer = null;
  document.removeEventListener("keydown", onKey);
  root.remove();
  if (opener?.isConnected) opener.focus({ preventScroll: true });
}
