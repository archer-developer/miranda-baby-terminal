# miranda-baby-terminal — project notes for AI agents

A phone-first PWA + Go backend (BFF) for parents to log feedings, diaper
changes and sleep with one tap, even at night, and to see the child's day
and medical card. Part of the Miranda family; the product requirements are
`docs/prd/index.md` and the binding contract is
`docs/specs/2026-12-09-baby-terminal-spec.md` (88 acceptance items, S-*,
spec rev 5). Family-wide rules: the workspace `STANDARDS.md` (synced copy
in this repo) and `miranda-service-skeleton`'s CLAUDE.md.

**Current state (walk journal added 2026-12-29, spec rev 7, not yet
deployed: the card must first deploy `log_walk`/`finish_walk`/`list_walks`/
`delete_walk` and add them to the terminal token's `allowed_tools`; push
added 2026-12-17, spec rev 5, not yet deployed or phone-verified; enabling
needs VAPID keys + `push.*` config on the host):** live and owner-confirmed (deployed since 2026-12-12,
host archer@miranda behind the nginx-proxy container at
baby.miranda.phoenixfw.net) — the full §3.2 API (auth relays, session
middleware, state/days/medcard/journal routes, /ws/state) and the PWA
(one-method login with passkey/password toggle, main screen with sheets
and undo, Day with date picker, Medical card with growth charts, Settings;
en/be/ru). Realtime journal updates shipped 2026-12-13 (spec rev 4,
S-75..S-78): card SSE /events → internal/cardstream → /ws/state →
realtime.js, plus the header StatusPill connection indicator; owner
confirmed the end-to-end flow. Plan D done (terminal token registered,
14-tool allowlist + events: true). Remaining: manual UI acceptance
S-41..S-70 on the phone (in progress), Plan C retention sign-off, and the
known Day-strip gap (a sleep tail started before yesterday is missing).

## Conventions

Follow the workspace STANDARDS.md and the skeleton's Conventions (comments
carry reasoning; no Docker/CGO; config defaults + partial merge + validate();
secrets only via `*_env`; error wrapping `<package/function>: <what>: %w`;
plain net/http + ServeMux; manual wiring in main.go; testify only;
`make check` before every commit). Terminal-specific:

- **No LLM, ever (C9).** No miranda-llm or LLM SDK in the module graph; a
  `go list -deps` test pins this (S-23). Only the spec §3.4 medical-card
  tools are called, enforced client-side before any network call (S-22) and
  server-side by the card's per-token allowlist.
- **No baby-data storage (C3).** No journal/medical data is ever persisted:
  the card is the single source of truth. Two storage exceptions: the
  push-subscription SQLite file (`data/push.db`, device endpoints/keys only —
  spec rev 5, §5.11) and the photo album (`data/photos/` + `data/album.db`,
  spec rev 6, §5.12 — the card has no place for photos). Backend memory holds the introspection cache (≤60 s),
  the MCP session and a ≤15 s write-origin hint; the browser stores only the
  §4.1 preference keys. The service worker caches nothing.
- **Identity is the backend's job (§5.1).** `userId` is always the
  miranda-auth-verified username; `subjectId` always a configured child.
  The browser can only pick a configured child. Access decisions belong to
  the medical card (`shared_with`/`writable_with`); the terminal omits
  unreadable children after the access probe and never reveals existence.
- **Verify-only auth client.** The terminal is miranda-auth client
  `baby-terminal` with `key_release: false`: logins verify credentials,
  never unlock keys; the PWA never requests the WebAuthn PRF extension.
  See miranda-auth ADR 001–003 and miranda ADR 001/015.
- **Secrets never logged** (§5.8): passwords, cookies, session tokens,
  bearer tokens, WebAuthn bodies — wrapped in a redacting type at decode.
- **UI on the shared design system.** The workspace `design-system/`
  (tokens, components, copy rules) is canonical; the terminal is friendlier
  and rounder but never forks tokens. Strings in en/be/ru (§7.8).

## Architecture

```
Browser PWA ──HTTPS, cookie──▶ this backend ──HTTPS, client token──▶ miranda-auth
     ▲                             │
     └──WS /ws/state───────────────┤──HTTPS, terminal token, MCP──▶ miranda-medical-card
                                   └──HTTPS, same token, SSE /events──▶ (journal-change signals,
                                                                        card ADR 015)
```

- `cmd/miranda-baby-terminal` — the only wiring point (skeleton order).
- `internal/config` — spec §9 tree; `public_origin` and `children[]` are
  required deployment facts with no safe default.
- `internal/envfile` — copied from the skeleton as-is.
- `internal/httpserver` — browser-facing routes (§3.2), session middleware,
  child selection, the spec's error mapping (USER_NOT_FOUND → 403 NO_ACCESS;
  INVALID_* on state routes → 409 STATE_CONFLICT with details.cause;
  upstream down → 502; auth down → 502 AUTH_UNAVAILABLE, never 401).
  Also `GET /ws/state` (ws.go): the live journal-change WebSocket, session-
  gated, fed by internal/cardstream; a change reaches a connection only if
  its session can see that child.
- `internal/cardstream` — SSE subscription to the card's `GET /events`
  (card ADR 015): same token and pinned CA as the MCP client
  (mcpclient.HTTPClient), reconnect with capped backoff and Last-Event-ID,
  `resync` broadcast on any disconnect. Messages are thin invalidation
  signals; the BFF still holds no domain data (C3) — the browser refetches.
- `internal/push` — Web Push (spec §5.11): the SQLite subscription store
  (pure-Go modernc, device config only), the Notifier (a second subscriber
  of cardstream next to /ws/state: classifies started/finished from the live
  card state, probes each user's access per signal, skips the writing
  device via Origins, localises per subscription, drops 404/410 endpoints),
  and the webpush-go sender. Wired in main.go only when `push.enabled`;
  `-gen-vapid` prints a key pair.
- `internal/album` — the photo album (spec §5.12): SQLite index (`photos`
  table), `Blobs` storage interface with the local `FSBlobs` (a NAS/Synology
  implementation replaces it next), pure-Go JPEG/PNG processing (EXIF
  orientation, 360 px centre-square thumbnail). Photos are readable only
  through the `/api/photos` controller — never a direct file link.
- `internal/authclient` — miranda-auth relay: password/passkey login,
  introspect with ≤60 s cache + generation-counter eviction, Info (60 s
  cache), pinned TLS.
- `internal/mcpclient` — go-sdk StreamableClientTransport, the §3.4
  allowlist enforced before any network call, typed StructuredContent
  decoding, 10 s per-call timeout, lazy reconnect (never replays a write).
- `internal/journal` — typed card entries, card-local ↔ RFC 3339 conversion,
  open-entity state (§4.4) and deterministic DayStats (§5.4, ported from the
  card's ask providers: overlap split, count/longest by start day, open
  sleep capped at 16 h, stale adds nothing).
- `internal/i18n` — the en/be/ru catalog (embedded JSON, Miranda's
  structure): Go templates, day-entry summaries and the browser share one
  source; default ru, cookie → Accept-Language → fallback (S-68).
- `internal/webui` — the PWA shells and static assets: content-hashed
  `/static/v<hash>/**`, network-only `/sw.js`, manifest, `/set-lang`;
  vanilla ES modules under `static/js/` (hash router, tab bar, api/store
  with coalescing, sheets/dialogs/toasts, undo §5.9, client-log batching,
  realtime.js — the /ws/state driver that refetches affected screens on
  journal-change signals, spec §5.7 rev 4);
  Tailwind v4 standalone CLI via `make css` (no Node), `styles.css`
  committed for go:embed.

## Testing

```bash
make test    # go test ./... -race
make check   # fmt + lint + test — run before every commit
```

testify only; one short test per scenario; table tests for flat
enumerations (validate() rejections). Upstream clients are tested against
in-memory fakes of the miranda-auth HTTP contract and the card's MCP tools
(the spec's S-26 cross-device flow is a fake-card test). No mocking
framework.

## Deploying

Production: `http_addr: 127.0.0.1:8796`, `tls.enabled: false`, behind the
host's Nginx at `https://baby.<MIRANDA_HOST>` (a subdomain of Miranda's
rp_id, so existing passkeys work). `scripts/deploy.sh` (skeleton pattern)
requires `MIRANDA_DEPLOY_HOST`, builds CSS first and never touches
host-side config/.env/data/logs. First deploy: register client
`baby-terminal` in miranda-auth and the terminal token in the card's
`auth.tokens[]` (deferred until deploy — Plan D Task 8 Step 4); check every
parent's auth username equals a card `users[].id` and each child's timezone
equals the card's (§5.1). See README.md.

## What's deliberately not here

- **An LLM** — the app is fully deterministic (C9); voice/chat stays in
  Miranda.
- **A journal database** — the medical card is the single source of truth (C3); only push subscriptions and the photo album are stored here.
- **Offline queueing / offline app shell** — online-only; the offline banner
  disables writes (§7.5).
- **Reminders** — no scheduled/time-based notifications (the config-driven
  main-screen `banners[]`, e.g. the daily 08:00 vitamin D one, are in-app
  hints only, dismissed per device in localStorage). Event push
  (start/finish feeding or sleep, diaper) exists (§5.11); live updates while
  the app is open remain the /ws/state stream, a separate mechanism.
- **Account management** — passkey/password management stays in Miranda's
  Profile screen.
- **Editing finished entries** — delete and re-log only; `edit_last_sleep`
  is not exposed.
- **In-feeding side switching** — the side split is entered at finish.
- **Docker / CI** — host-native systemd --user binary; `make check` is the
  gate (family decision).