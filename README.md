# Miranda Baby Terminal

**A baby journal you can use half-asleep: one tap to log a feeding, a diaper or a sleep — and a clear picture of the child's day and health, on your phone.**

This is a module of [Miranda](https://github.com/archer-developer/miranda) — a home voice assistant. At night, voice is the wrong tool: you don't want to talk to a speaker next to a sleeping baby. The terminal is the quiet path — an installable phone app (PWA) with a Go backend. It keeps no data of its own: every entry lands in [Miranda Medical Card](https://github.com/archer-developer/miranda-medical-card), the family health record, and the same entries are what Miranda answers questions about by voice.

```
   One tap at 3 a.m.                The terminal             The medical card
   "feeding started"         ───▶   BFF + PWA   ───▶         the child's journals
   phone / home screen       ◀──────────────────────────    day totals, growth
```

**Status: live** — deployed and in daily family use since 2026-12-12.

## Screenshots

| Main — one tap per event | Baby's day — the 24-hour strip |
|:---:|:---:|
| <img src="docs/screenshots/main.png" alt="Main screen: start feeding, change diaper, and an open sleep session with a live timer" width="320"> | <img src="docs/screenshots/day.png" alt="Baby's day screen: summary cards, the 24-hour sleep/feeding/diaper strip, and the entry list" width="320"> |
| <img src="docs/screenshots/main-be.png" alt="Main screen in Belarusian: start feeding, change diaper, start sleep log" width="320"> | <img src="docs/screenshots/day-be.png" alt="Baby's day screen in Belarusian: summary cards, the 24-hour strip, and the entry list" width="320"> |

The main screen keeps an open session (here — a sleep with a live timer) one tap away from finishing; the day screen shows totals, the shared sleep/feeding track with diaper dots, and the entry list. Dark theme; top row in English, bottom row in Belarusian — Russian is available too.

---

## What it can do

### 🌙 Logging at night, without voice and without light
Big buttons, a dark theme, and one tap per event: start a sleep or a feeding when it begins, finish it when it ends — the open session stays on the main screen until you close it. Instant events (a bottle, a diaper) are logged in a single tap. Mistakes are undone from a toast, not by digging through lists. Details — minutes per breast, millilitres, formula name, foods, stool — live in a bottom sheet that opens only when you want them.

### 🍼 Every kind of feeding and every kind of diaper
Breast (left, right or both, with minutes per side), expressed milk and formula (offered and eaten ml, formula name), water, and solids (foods, grams, "first time" flag). Diapers: wet, dirty, mixed, or a check that turned out dry — with stool colour and consistency when they matter. Sleep: night or day, with a wake-up count.

### 📅 The day at a glance
A 24-hour strip paints the whole day: sleep and feeding bars share one track (they cannot happen at the same time), diaper dots sit on their own lane, and every hour has a tick. Summary cards count feedings, total and longest sleep, and diaper changes. By default you see today and yesterday; a date picker opens any pair of days in the past. Below the chart — the entry list with details, delete, and "set the end time" for a finish you forgot to log.

### 📈 The medical card, readable
The child's profile, planned actions with overdue ones first, and weight/height as growth charts — the raw measurement tables stay underneath, collapsed, never deleted. If one section fails upstream, the rest of the card still renders.

### 👨‍👩‍👧 Several children, family access
The child switcher shows exactly the children the medical card grants to the logged-in parent — never more. Every entry records who logged it, so both parents see one shared journal.

### 🔔 A nudge when the other parent logs something
Turn on notifications in Settings and each device gets a push when anyone starts or finishes a feeding or a sleep, or changes a diaper — whether it was tapped in the app or said to Miranda by voice. The device that logged it is not nagged. (Off by default; the server needs a VAPID key pair — see `config/config.yaml.dist`. On iPhone, install the app to the Home Screen first.)

### 🔐 Grown-up login, vault-grade privacy
Sign in with a passkey (Face ID / fingerprint) or a password — one method at a time, with a toggle between them. The browser never talks to the auth service or the medical card directly: the backend holds the only tokens, and the terminal stores no baby data (only the push-notification device list). All data stays in the medical card on your own server.

### 📲 Installs like an app
Add it to the home screen and it runs full-screen like a native app; an install banner explains how (on iOS — Share → Add to Home Screen). Light and dark themes, three languages (English, Belarusian, Russian), and a Settings screen with the child switcher, language, theme, undo window, build version and a force-refresh button.

---

## Where to read more

- Product requirements: `docs/prd/index.md`
- Binding spec (65 acceptance items): `docs/specs/2026-12-09-baby-terminal-spec.md`
- Documentation index: `docs/README.md`

## How it works

The backend (BFF) holds the only secrets: its `miranda-auth` client token
(verify-only, `key_release: false`) and its **own** medical-card MCP token
with a server-side tool allowlist. The browser never talks to either
upstream directly. All data comes from the medical card; the terminal
stores nothing. No LLM is involved — every screen is deterministic.

## Development

```bash
make tools   # goimports + golangci-lint + the Tailwind v4 standalone CLI (no Node)
make css     # regenerate internal/webui/static/css/styles.css after markup changes
make check   # fmt + lint + test -race — the quality gate
make run     # css + build + run (needs config/config.yaml and .env, see below)
```

`styles.css` is committed (go:embed needs it at build time); `bin/` is
gitignored. `make build` and `make deploy` always rebuild the CSS first.

Local config: copy `config/config.yaml.dist` to `config/config.yaml`, set
`public_origin` and `children[]`; copy `.env.example` to `.env` and fill
both tokens. `GOPRIVATE=github.com/archer-developer/*` is required for the
family's private modules; local multi-repo dev uses the workspace `go.work`.

## First deploy

1. Register client `baby-terminal` in miranda-auth (`key_release: false`,
   `allowed_origins: [https://baby.<MIRANDA_HOST>]`) and the terminal token
   in the medical card's `auth.tokens[]` with the spec §3.4 allowlist
   (the 14 journal/profile tools, nothing else).
2. Deploy-time identity checks (§5.1): every parent's auth username must
   equal a medical-card `users[].id`; each configured child's timezone must
   equal the card's `users[].timezone` for that child. A mismatch shows the
   user "Нет доступа", indistinguishable from a real refusal.
3. On the host: copy `config.yaml.dist` → `config/config.yaml`
   (`http_addr: 127.0.0.1:8796`, `tls.enabled: false`,
   `public_origin: https://baby.<MIRANDA_HOST>`, `children[]`), create
   `.env` with both tokens (see `.env.example`).
4. Nginx and the certificate (manual; `deploy.sh` touches neither):
   - let the proxy's port-80 server answer ACME challenges for
     `baby.<MIRANDA_HOST>`;
   - add `baby.<MIRANDA_HOST>` to the existing certificate (or issue a new
     one). Passkeys and PWA install need a trusted certificate — a
     self-signed one is not enough;
   - fill in `deploy/nginx/baby.conf.example` (placeholders only in the
     repo), install it into the proxy's config directory, validate with
     `nginx -t` and reload.
5. `MIRANDA_DEPLOY_HOST=user@host ./scripts/deploy.sh` — builds CSS + a
   static linux/amd64 binary, installs a systemd --user unit, swaps the
   binary atomically, warns when linger is off and smoke-checks
   `/healthz` (5 retries, non-zero exit on failure). Never touches
   host-side config/.env/data/logs.
6. Verify in a browser: login by passkey and by password, the child list
   matches the card's access, a test log appears in Miranda's voice flow.

7. Optional — push notifications (spec §5.11): run
   `./miranda-baby-terminal -gen-vapid` once and paste the two lines into the
   host `.env`; set `push.enabled: true` and `push.subject: "mailto:…"` in
   `config/config.yaml`; restart. Keep the key pair — changing it
   invalidates every device's subscription. Each parent then turns the
   toggle on in Settings → Notifications on each device.

8. Photo album (spec §5.12, on by default): photos go to `data/photos/`
   and the index to `data/album.db` (both created on start, never touched by
   `deploy.sh`). The proxy must accept upload bodies up to
   `album.max_upload_mb` (25): add `client_max_body_size 30m;` for
   `/api/photos` (see `deploy/nginx/baby.conf.example`) and reload.

Host details are deliberately kept out of this repository.

## License

PolyForm Noncommercial 1.0.0, as the rest of the family.