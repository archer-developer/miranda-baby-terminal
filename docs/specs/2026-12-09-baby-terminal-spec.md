# Spec: Miranda Baby Terminal (MVP)

> **PRD:** ../prd/index.md
> **PRD rev:** initial (no revision marker)
> **Depends on:** (both shipped 2026-12-12)
> - miranda-auth extraction — executed; plan archived at `miranda-auth/docs/plans/archive/2026-12-09-miranda-auth-extraction-plan.md`, decisions in `miranda-auth/docs/adr/001–003` (sibling repos)
> - the medical-card changes in §4.2 — shipped; `miranda-medical-card/docs/adr/014-finish-feeding-and-per-token-allowlist.md` (sibling repo)
>
> **Tier:** Full
> **Status:** draft rev 3. Rev 2 folded in the spec review swarm and the decisions of 2026-12-09. Rev 3 (2026-12-10) aligns the `miranda-auth` parts (§3.2 login routes, §3.3, S-2, S-72–S-74) with the final contract in the extraction plan §4.2 (rev 3) and Plan A; the superseded text is marked in place. Rev 4 (2026-12-13) adds live journal updates: `/ws/state` (§3.2), the push refresh trigger (§5.7) and S-75–S-77, fed by the card's SSE stream (card ADR 015). Rev 5 (2026-12-17) adds Web Push (§5.11, S-79–S-88): a notification when anyone starts/finishes a feeding or sleep or logs a diaper change, from the same card signal as `/ws/state`; this reverses the earlier "no push" decision (C1, §7.7, §11) and carves a storage exception out of C3 for push subscriptions (§4.1). Rev 6 (2026-12-19) adds the baby photo album (§5.12, S-89–S-96; PRD `../prd/2026-12-19-photo-album.md`): a fourth tab, `/api/photos` routes, a second storage exception to C3 (photos have no home in the card). Rev 7 (2026-12-29) adds the walk journal (§5.3, S-99–S-106; PRD `../prd/2026-12-29-walk.md`): main-screen start/finish with timer, `/api/walks/*` routes, the card's `log_walk`/`finish_walk`/`list_walks`/`delete_walk` tools (card ADR 016), Day entries and card, push and undo.

The PRD has no outcome IDs. This spec labels the PRD's items as follows and traces acceptance items to these labels:

| ID | PRD item |
|---|---|
| P1 | Login by biometrics or password, same mechanism and key store as Miranda, keys managed in Miranda |
| P2 | Main screen with big actions: start/end feeding with timer, diaper change, fell asleep/woke up with timer |
| P3 | Bottom menu: Main, Baby's day, Medical card |
| P4 | Baby's day: feeding, sleep and diaper stats for today and yesterday, visually separated |
| P5 | Medical card: vitals, labs, recommendations, vaccinations (analog of the Miranda profile) |
| C1 | Same technologies as Miranda |
| C2 | All data via medical-card MCP tools; UI matches tool formats and lets the user give every needed field |
| C3 | The app stores no baby data; the medical card is the single source of truth. Exception (rev 5): device push subscriptions (§4.1) — device config, not a copy of the card's records |
| C4 | Miranda's design, friendlier and playful |
| C5 | Light and dark themes |
| C6 | Auto-refresh on screen open and app resume, plus a manual refresh button |
| C7 | Loading indicator |
| C8 | Detailed logs of user actions and medical-card requests/responses |
| C9 | No LLM; fully deterministic |

**Decisions taken (2026-12-09):**

| Decision | Outcome |
|---|---|
| Architecture | A Go backend (BFF) plus a PWA in Miranda's stack |
| Auth | Through `miranda-auth` with a static client token. The terminal only verifies identity and never unlocks keys. |
| Children | Configured in the terminal; the medical card decides access |
| Open feeding (D1) | Lives in the medical card as a feeding with no end time; closed by a new `medical.finish_feeding` tool |
| Medical-card token | Per-token tool allowlist in the card |
| Theme | Miranda's two-state toggle |
| Undo (D3) | A 10 s "Отменить" toast after every log, start and finish, switchable off in Settings |
| Language (D4) | en, be, ru, chosen in a Settings screen, which is also where the child is chosen |
| Address (D2) | `https://baby.<MIRANDA_HOST>`: its own origin under Miranda's `rp_id` (`<MIRANDA_HOST>`), so existing passkeys work unchanged. Behind the host's Nginx reverse proxy. |

## 1. Overview

A small phone-first web app (installable PWA) for parents to log feedings, diaper changes and sleep with one tap, even at night. It shows today's and yesterday's totals as fixed charts and tables, and the child's medical card.

- **Single source of truth:** everything is read from and written to the Miranda medical card.
- **Cross-device:** a feeding or sleep can be started on one device, or by voice through Miranda, and finished on another.
- **Own backend:** the app's backend holds the medical-card credentials and logs in through the shared `miranda-auth` service.

## 2. Background & Motivation

See the PRD. In short: voice or chat input through Miranda is inconvenient at night and for "how did the day go" questions. LLM-formatted answers also vary between runs, while parents want a stable visual format.

## 3. API Contract

### 3.1 Architecture and trust

```
Browser PWA  ──HTTPS, cookie──▶  baby-terminal backend (Go)  ──HTTPS, client token──▶  miranda-auth
                                         │
                                         └──HTTPS, terminal token, MCP Streamable HTTP──▶  miranda-medical-card /mcp
```

- **Secrets.** The backend is the only component holding secrets: its own `miranda-auth` client token, and its **own** medical-card token. The medical-card token is never shared with Miranda.
- **Identity on MCP calls.**
  - `userId` is always the logged-in username.
  - `subjectId` is always a child from the terminal's config (`children[]`).
  - The browser never sets `userId`. It can only pick which configured child to act on (§5.1).
- **Access control is the medical card's job.**
  - The card checks the child's `shared_with`/`writable_with` for `userId`.
  - The card's per-token allowlist (§4.3) limits the terminal's token to the tools in §3.4 server-side. A compromised terminal therefore cannot call LLM tools or document tools.
- **Trust boundary.** Within that boundary the card trusts the `userId` the terminal sends. The terminal sends only the username that `miranda-auth` verified.

### 3.2 Terminal HTTP API (browser ↔ backend)

**Format.** JSON in and out. Times sent to the browser are RFC 3339 with offset, in the selected child's timezone. Times from the browser are RFC 3339 with offset.

**Authentication.**
- All `/api/*` routes except the login routes need a session cookie that is valid per introspection; otherwise the response is `401 UNAUTHENTICATED`.
- The cookie is `baby_terminal_session`: host-only, HttpOnly, Secure, SameSite=Lax. This name never collides with Miranda's `miranda_session` on the same host.

**Child selection.**
- Every data route takes a `child` query parameter, which must be a configured `children[].id`. Otherwise the response is `400 UNKNOWN_CHILD`.
- With exactly one configured child, `child` is optional. With several, a missing `child` gives `400 CHILD_REQUIRED`.

**Errors.** The error shape is `{"error":{"code","message"}}`.

| Situation | Response |
|---|---|
| Medical card returns `USER_NOT_FOUND` | `403 NO_ACCESS`. The card uses this for "unknown caller", "no read" and "no write" alike (§5.1). |
| Medical card returns another `INVALID_*` code | `422` with the same code |
| `INVALID_*` on a state-changing route (`/api/feedings*`, `/api/sleeps/*`, `/api/walks/*`) | `409 STATE_CONFLICT` instead, with the card's code in `details.cause` (§5.5) |
| Medical card unreachable or timing out (10 s) | `502 UPSTREAM_UNAVAILABLE` |
| `miranda-auth` unreachable during introspection | `502 AUTH_UNAVAILABLE`. **Not** a 401, and the cookie is kept. |
| `miranda-auth` `INVALID_CREDENTIALS` on password login | `401 INVALID_CREDENTIALS` |
| `miranda-auth` `RATE_LIMITED` on password login | `429 RATE_LIMITED`, passing `Retry-After` through; the login page says "too many attempts, try again in N min" |
| `miranda-auth` `INVALID_ASSERTION` or `INVALID_CEREMONY` on passkey login | `401 PASSKEY_FAILED`; the login page offers to try again (a new begin) |
| `miranda-auth` `ORIGIN_NOT_ALLOWED` or `BAD_CREDENTIAL` | `400 PASSKEY_FAILED` (a misconfiguration or a broken browser; logged at `Warn`) |

**Routes.**

| Route | Input | Output |
|---|---|---|
| `GET /healthz` | n/a | `200 ok` (no auth, no detail) |
| `GET /login`, `GET /` | n/a | HTML shells (Go templates); `/` redirects to `/login` without a session |
| `GET /sw.js`, `GET /static/v<hash>/**`, `GET /static/manifest.webmanifest` | n/a | Unauthenticated. Content-hashed cache-forever static files, as in Miranda. |
| `POST /api/auth/password` | `{username, password}` | `{user}` + `Set-Cookie`. Relays to `miranda-auth /v1/login/password`. As a `key_release: false` client, the login only verifies the password; it never unlocks a key. |
| `POST /api/auth/webauthn/begin` | `{}` | `{challenge_id, public_key_options}`. Relays `miranda-auth /v1/webauthn/login/begin`, which takes **no body**. ~~The backend adds its own `public_origin` from config.~~ *Superseded (rev 3): there is no `origin` parameter. `miranda-auth` reads the origin from the browser's `clientDataJSON` at finish and checks it against this client's `allowed_origins`; the ceremony is bound to the `baby-terminal` client.* |
| `POST /api/auth/webauthn/finish` | `{challenge_id, credential}` | `{user}` + `Set-Cookie`. Relays `{challenge_id, credential}` unchanged. Never unlocks. The PWA **must not request the PRF extension** (no `extensions.prf` in `navigator.credentials.get()`); if a browser sends PRF results anyway, `miranda-auth` ignores them and logs a warning. |
| `POST /api/auth/logout` | `{}` | `{}`. Clears the cookie, calls `/v1/logout`, evicts the introspection cache entry. |
| `GET /api/session` | n/a | `{user, children:[{id, displayName, birthDate, timezone}]}` from config |
| `GET /api/push/config` | session cookie | `{enabled, publicKey?}` — whether push is configured and the VAPID public key to subscribe with (rev 5, §5.11) |
| `PUT /api/push/subscription` | session cookie + `X-Device-Id` | Body `{endpoint, keys:{p256dh,auth}, lang}`; registers/refreshes this device for the session user. `204`; `400` for a non-https/IP/localhost endpoint, missing keys or device id. Mounted only when push is enabled. |
| `DELETE /api/push/subscription` | session cookie | Body `{endpoint}`; removes the session user's registration. `204`. |
| `GET /ws/state` | session cookie (same gate as `/api/*`) | WebSocket of thin journal-change signals: `{type:"changed", kind, action, child, entryId}` or `{type:"resync"}`. Fed by the card's `GET /events` SSE stream (card ADR 015) via the BFF; a change reaches a connection only if its session can see that child. No replay — the client refetches on every (re)connect. |
| `GET /api/state` | n/a | `{serverTime, openFeeding?, openSleep?, staleSleep?, lastFeeding?, lastDiaper?, lastSleepEnd?, openWalk?, staleWalk?, lastWalkEnd?}` (§5.2–5.3) |
| `POST /api/feedings/start` | `{type: breast\|expressed_milk\|formula, breastSide?, offeredMl?, formulaName?, startedAt?}` | `{feeding}` |
| `POST /api/feedings/finish` | `{feedingId, endedAt?, breastSide?, leftMinutes?, rightMinutes?, eatenMl?, offeredMl?, formulaName?, note?}` | `{feeding}` |
| `POST /api/feedings` | a full `FeedingEntryInput` (instant log: water, solids, a past bottle) | `{feeding}` |
| `POST /api/diapers` | `{type, changedAt?, stoolColor?, stoolConsistency?, note?}` | `{diaper}` |
| `POST /api/sleeps/start` | `{type?: nap\|night\|auto (default auto), place?, startedAt?}` | `{sleep}` |
| `POST /api/sleeps/finish` | `{endedAt?, wakeups?}` | `{sleep}` |
| `POST /api/walks/start` | `{startedAt?}` | `{walk}` |
| `POST /api/walks/finish` | `{endedAt?}` | `{walk}` |
| `GET /api/days` | `?date=YYYY-MM-DD` optional (the newer day of the pair; default today; future → 400) | `{today: DayStats, yesterday: DayStats, generatedAt}` (§5.4) |
| `DELETE /api/entries/{kind}/{id}` | kind ∈ `feeding\|diaper\|sleep\|walk` | `{deleted}` |
| `GET /api/medcard` | n/a | `{profile, plannedActions, vitalSigns, errors?, generatedAt}` |
| `POST /api/client-log` | `{events:[{ts, screen, action, child?, details?}]}` (≤50 per call; more → 400) | `204` |

### 3.3 Upstream: `miranda-auth`

The contract is in the extraction plan §4.2 (rev 3, implemented by Plan A). The terminal is client `baby-terminal` with `key_release: false`, which means:
- logins from it **verify the credentials only**: no keyring unlock or bootstrap;
- its sessions never affect a key's lock state;
- it cannot call passkey management or `/v1/keys` (`403 FORBIDDEN`).

*Superseded (rev 3): earlier drafts of this section and §3.2 assumed `login/begin {origin}`, a separate `prf_output` field rejected with `PRF_NOT_ALLOWED`, `CHALLENGE_EXPIRED`, `display_name` and `credentials/delete → {deleted}`. None of these exist.* The parts of the final contract the terminal uses:

| Call | Request | Response | Errors the terminal handles |
|---|---|---|---|
| `POST /v1/login/password` | `{username, password}` | `{session_token, expires_at, key_bearing, user:{username, full_name?}}` (`key_bearing` is always false for this client) | `INVALID_CREDENTIALS` 401, `RATE_LIMITED` 429 + `Retry-After` |
| `POST /v1/webauthn/login/begin` | no body | `{challenge_id, public_key_options}` | `WEBAUTHN_DISABLED` 404 |
| `POST /v1/webauthn/login/finish` | `{challenge_id, credential}` | as password login | `INVALID_CEREMONY` 401 (expired, reused, or begun by another client), `INVALID_ASSERTION` 401, `ORIGIN_NOT_ALLOWED` 403, `BAD_CREDENTIAL` 400 |
| `POST /v1/sessions/introspect` | `{session_token}` | `{active, user?, expires_at?}` | none (`{"active":false}` covers every inactive case) |
| `POST /v1/logout` | `{session_token}` | `{}` | none (idempotent) |
| `GET /v1/info` | n/a | `{webauthn_enabled}` | |
| any | | | `UNAUTHORIZED_CLIENT` 401 (wrong client token: logged at `Error`, the browser gets `502 AUTH_UNAVAILABLE`) |

The display name for the UI is `user.full_name`, falling back to `user.username`. The rate limit counts failures per (username, `baby-terminal`), so failures here never lock the user out of Miranda.

### 3.4 Upstream: medical-card tool allowlist

**Allowed** (deterministic, no LLM):
- `medical.log_feeding`, `medical.finish_feeding` (new, §4.2), `medical.list_feedings`, `medical.delete_feeding`
- `medical.log_diaper`, `medical.list_diapers`, `medical.delete_diaper`
- `medical.log_sleep`, `medical.finish_sleep`, `medical.list_sleeps`, `medical.delete_sleep`
- `medical.log_walk`, `medical.finish_walk`, `medical.list_walks`, `medical.delete_walk` (rev 7)
- `medical.profile`, `medical.planned_actions`, `medical.list_vital_signs`

The terminal enforces this list client-side (S-17), and the card enforces the same list server-side through the terminal token's `allowed_tools` (§4.3).

**Transport:**
- Official `github.com/modelcontextprotocol/go-sdk` `StreamableClientTransport`, client name `miranda-baby-terminal`.
- Bearer token from the env var named by `medical_card.token_env`.
- TLS with a pinned `ca_cert`.
- Per-call timeout 10 s. Reconnect on session loss.
- Results are decoded from `StructuredContent` into typed structs.

## 4. Data Model

### 4.1 The terminal stores no domain data (C3)

- **Photos (rev 6, §5.12).** The album is the second storage exception: photo files under `data/photos/` and their index in `data/album.db`. The card has no place for photos; no journal data is involved.
- **No database file for baby data.** Besides the album index, the only database is the push-subscription SQLite file (`push.db`, rev 5): one row per subscribed device — endpoint, keys, the parent's username, the device id and language. No journal entry, child field or medical content is ever written to it; the notification text is derived from the live card state and forgotten.
- **Browser storage:** UI preferences only, per device:
  - `localStorage` keys `baby-terminal-theme` (`light|dark`), `baby-terminal-last-login-method`, `baby-terminal-child` and `baby-terminal-undo` (`on|off`, default `on`), plus (rev 5) `baby-terminal-push` (`on` when this device opted into notifications) and `baby-terminal-device` (a random per-install id sent as `X-Device-Id`, used only to skip the writing device when pushing) and `baby-terminal-banner-<id>` (ms timestamp of the last tap on a main-screen banner). Banners come from the config `banners[]` (id, enabled, type `reminder|info|warning`, icon, per-language message, frequency `once|daily@HH:MM|interval`), are published by `GET /api/session` (enabled ones only) and reappear per their frequency; the default list is one daily 08:00 vitamin D reminder, switched off with `enabled: false`;
  - the cookie `baby_terminal_lang` (`en|be|ru`), which the server reads to render the HTML shells in the right language.
- **Service worker:** network-only, like Miranda's `sw.js`. It caches nothing, including the app shell. The static files are cached by HTTP cache headers, and `/api/*` responses are never cached.
- **Backend memory:** only the introspection cache (≤60 s), the MCP client session and (rev 5) a ≤15 s memory of which device just wrote which journal (push de-duplication).
- **Browser memory:** a per-child, per-screen store (stale-while-revalidate) so tab switches don't show skeletons again. It is cleared on logout and on reload.

### 4.2 Medical-card change: `medical.finish_feeding` (prerequisite, in `miranda-medical-card`)

There is no schema change: `journal_feeding.ended_at` is already nullable. A feeding is **started** with the existing `medical.log_feeding`, with every field known at start and no `endedAt`. This works the same from Miranda by voice and from the terminal.

**New tool `medical.finish_feeding`**

- **Input:**
  - `userId` (required);
  - `subjectId?`;
  - `feedingId?` (default: the subject's most recent feeding with no `endedAt` that started within the last 4 h);
  - `endedAt?` (default now);
  - `breastSide?` (breast only: `left|right|both`);
  - `leftMinutes?`, `rightMinutes?`, `eatenMl?`, `offeredMl?`, `formulaName?`, `note?`.
- **Output:** a `FeedingOutput`.
- **Write access:** needs `writable_with`, same as `log_feeding`. Another user's or an unknown id behaves exactly like not-found.

**Rules:**
1. The target must exist and have no `endedAt`. Otherwise `INVALID_FEEDING`, with the message "already finished" or "no open feeding".
2. Allowed types are `breast`, `expressed_milk` and `formula`. Other types give `INVALID_FEEDING`.
3. **Merge.** Fields given override the stored ones. The merged row is validated with the same rules as `log_feeding`:
   - `endedAt` must be later than `startedAt` and at most 4 h after it;
   - fields must belong to the type;
   - `leftMinutes` and `rightMinutes` must be 1..120, and must not contradict `breastSide`;
   - `eatenMl` must be 0..500 and ≤ `offeredMl`.
4. **Breast minutes default.** If no minutes are given and `breastSide` is `left` or `right`, that side gets `round((endedAt − startedAt)/1 min)`, clamped to 1..120. For `both`, both minutes are required, else `INVALID_FEEDING`.
5. **Concurrency guard.** The write is `UPDATE … WHERE id=? AND user_id=? AND ended_at IS NULL`. 0 rows affected gives `INVALID_FEEDING` "already finished". When two devices finish at once, exactly one succeeds.
6. **No duplicate check** on finish. No LLM, no profile rebuild.

**Other medical-card changes:**
- **Storage:** `FeedingRepository.Finish(ctx, id, userID string, patch FeedingPatch) (Feeding, error)`.
- **Docs:** `docs/domain/15-feeding.md` §4 ("нет редактирования" → "закрытие через `finish_feeding`"), `docs/mcp/11-journals.md` (the new tool), and the tool list in `docs/mcp/01-overview.md`.
- **Miranda's LLM:** the tool description tells Miranda's model to use `finish_feeding` for "закончила кормить" instead of logging the feeding again.
- **Unchanged:** `medical.ask`'s FeedingProvider (a feeding without an end time is already a valid row) and duplicate detection in `log_feeding`.

### 4.3 Medical-card change: per-token tool allowlist (prerequisite)

- **Config:** the medical card gains `auth.tokens[]: {name, token_env, allowed_tools?}`.
- **Behaviour:**
  - an empty `allowed_tools` means all tools, so Miranda's token keeps today's behaviour;
  - a call to a tool outside the token's list returns an MCP tool error `FORBIDDEN_TOOL`;
  - `tools/list` returns only the allowed tools.
- **Backward compatibility:** the existing `auth_token_env` keeps working as an implicit `{name: default}` entry.
- **Validation:** `validate()` rejects duplicate names and unknown tool names.

### 4.4 Open-entity definitions (terminal side)

- **Open feeding:** a `list_feedings` entry (window `yesterday..today`) with:
  - no `endedAt`;
  - no `leftMinutes`, `rightMinutes` or `eatenMl`;
  - type `breast`, `expressed_milk` or `formula`;
  - a start within the last 4 h.

  If several match (e.g. voice and terminal both started one), `openFeeding` is the most recent and `/api/state` adds `extraOpenFeedings: n`.
  A matching feeding older than 4 h is not "open". It appears in the Day list as "без окончания" with the action "Указать окончание", which calls `finish_feeding` with `feedingId` and a required `endedAt`.
- **Open sleep:** a `list_sleeps` entry (window `today-2..today`) with `open: true`.
  - If its elapsed time is over 16 h, it is reported as `staleSleep` instead of `openSleep` (§5.3).
  - An open sleep older than the window is detected through the card's "another sleep is already open" error (§5.3).
- **Open walk:** a `list_walks` entry (window `today-2..today`) with `open: true`.
  - If its elapsed time is over 16 h, it is reported as `staleWalk` instead of `openWalk` (§5.3).

## 5. Business Logic & Rules

### 5.1 Identity and access

**`userId`** is the auth username for every call. Deploy-time check: every parent's auth username must equal a medical-card `users[].id`. A mismatch shows the user "Нет доступа", indistinguishable from a real refusal; the README for the deploy says so.

**Children** come from the terminal config (`children[]`: `id`, `display_name`, `birth_date`, `timezone`).
- Each `id` is the medical card's id for that child and is sent as `subjectId`.
- Each `timezone` must equal the card's `users[].timezone` for that child (a deploy-time check).

**Access probe.**
- On login and every `/api/session`, the backend probes each configured child with `list_diapers` (`limit: 1`, today) as the user.
- Children answering `USER_NOT_FOUND` are **omitted** from `/api/session`, so names of children the user can't read are never shown.
- Probe results are cached per session for 10 min.
- If no child remains, the app shows a single screen "Нет доступа ни к одному малышу" with a logout button.

**Write access** cannot be probed without writing. The first `403 NO_ACCESS` on a write marks the child read-only for this session in browser memory:
- write buttons are disabled and show "Только просмотр";
- delete actions are hidden.

**Child selection** (in Settings, §7.8):
- With one visible child, it is never rendered.
- With several, it sits in the header.
- The selection is stored in `baby-terminal-child`; a stored id that is not in `/api/session` falls back to the first child.
- With one visible child, Settings shows that child but no choice.
- With several, the header shows the selected child's name; tapping it opens Settings.

### 5.2 Feeding

**Start** ("Начать кормление") opens a type picker: Грудь, Сцеженное молоко, Смесь, Вода, Прикорм. The last-used type is highlighted; any choice takes one tap.

| Type | What happens |
|---|---|
| Грудь | A second row asks Левая / Правая / Обе. The tap calls `POST /api/feedings/start {type: breast, breastSide}` → `log_feeding` with no `endedAt`. |
| Сцеженное молоко / Смесь | Starts at once. An optional `offeredMl` and (formula) `formulaName` can be set in the same sheet before "Начать"; the last-used formula name is prefilled. |
| Вода / Прикорм | Not timed. Opens the instant form (`POST /api/feedings`): water needs `eatenMl`; solids need `foods[]` with `food` and an optional `eatenG` and `firstTime`. |

**Timer:**
- elapsed time since `startedAt`, with a clock offset recomputed from each response's `serverTime` (ticks measured with `performance.now()`);
- the started side is shown for breast;
- there is **no side-switch button**: the side split is entered at finish (see Out of Scope).

**Finish** ("Окончить кормление") opens a sheet for `openFeeding.feedingId`, prefilled:
- **Breast:**
  - side defaults to the started side, changeable to Обе;
  - one side: the minutes default to the elapsed time;
  - Обе: two minute steppers that default to half of the elapsed time each.
- **Bottle/formula:** `eatenMl` (required) and `offeredMl`, both with step 10, plus `formulaName`.
- **All types:** "Изменить время окончания" and an optional note.

"Сохранить" calls `POST /api/feedings/finish`. "Удалить кормление" (with an in-app confirmation) calls `DELETE /api/entries/feeding/{id}`.

**Limits** are prevented in the UI as well as checked by the card:
- minutes are clamped to 1..120 with a warning;
- an elapsed time over 4 h forces the end-time picker, with a maximum of start + 4 h;
- `eatenMl` must be 0..500 and ≤ `offeredMl`.

**Cross-device:** a feeding started by voice or on another phone appears as `openFeeding` after the next state fetch, and can be finished here.

### 5.3 Diaper and sleep

**Diaper** ("Поменять подгузник") opens a sheet with four big buttons:
- Мокрый (`wet`) and Сухой (`dry`) log immediately;
- Грязный (`dirty`) and Смешанный (`mixed`) open optional stool color and consistency chips (the card's exact enums), then "Сохранить".

**Sleep:**
- "Заснул" calls `log_sleep` with no `endedAt` and `type: auto`. A place is optional; the last-used place is preselected.
- With an open sleep, the button shows "Проснулся" and a timer.
- "Проснулся" calls `finish_sleep`, which needs no id. For a night sleep the sheet optionally asks for `wakeups`.

**Stale sleep** (elapsed > 16 h, `staleSleep`):
- The button reads "Незакрытый сон с {time}".
- A tap opens a sheet with "Когда проснулся?" (a required time picker within start + 16 h) and "Удалить этот сон".
- Such a sleep is never offered for one-tap finish.

**Walk** ("Начать прогулку" / "Закончить прогулку"):
- No extra options: "Начать прогулку" calls `log_walk` with no `endedAt` (no fields); the button turns active with a timer.
- "Закончить прогулку" calls `finish_walk` with no id (one tap, no options). Undo deletes the closed walk and re-creates it at its original start and end.
- **Stale walk** (elapsed > 16 h, `staleWalk`): the button reads "Незакрытая прогулка с {time}"; a tap opens a sheet with "Когда вернулись с прогулки?" (required time within start + 16 h) and "Удалить эту прогулку". As with sleep, an "already open" conflict with no open walk in state opens the same sheet.
- Walks appear in the Day list ("Прогулка · 45 мин" / "Прогулка · без окончания") and can be deleted there; the Day summary has a Walk card.

**Sleep older than the fetch window.** If "Заснул" returns `STATE_CONFLICT` with the card's "already open" cause and `/api/state` shows no open sleep, the UI opens the same sheet. In this case it calls `finish_sleep` with the chosen `endedAt`; no id is needed.

**Time correction.** Every log, start and finish sheet has "Изменить время":
- a date + time picker, native `<input type="datetime-local">`, defaulting to now;
- at most +1 h into the future, as the card allows;
- dates across midnight are allowed.

**Feeding and sleep are independent.** Both can be open at once, and the main screen shows both timers (§7).

### 5.4 Day statistics (P4)

The backend computes these deterministically in Go, porting the rules of `miranda-medical-card/internal/ask/{feeding,diaper,sleep}_provider.go` and ADR 013 §5.2.

**Windows.** A day is `00:00–24:00` in the child's timezone. Today's window ends at `now`.

**Date picker (owner decision 2026-12-13).** `?date=YYYY-MM-DD` selects any pair of days: the picked date is the newer block, the day before it the older one; omitted means today/yesterday (the default). The date is the child's local calendar day; a malformed or future date is `400 BAD_REQUEST`. For a past pair both windows are full days (the newer one does not end at `now`), there is no now-line, and an open sleep's carried tail runs to the day's end. The JSON keys stay `today`/`yesterday`; the actual dates are in `date`. The selection is memory-only (C3) and survives refreshes and writes; "Сегодня" resets it.

**Fetches** (relative to the newer day of the pair):
- `list_feedings` and `list_diapers` with `newer-1..newer`;
- `list_sleeps` with `newer-2..newer`;
- `list_walks` with `newer-1..newer`;
- `limit=200` each;
- `truncated` sets `incomplete=true`.

**`DayStats` fields:**

| Field | Contents |
|---|---|
| `date` | the day |
| `feedings` | `{count, byType, breastMinutes:{left,right}, ml:{expressed_milk,formula,water}, solidsGrams, lastAt?, open?}`. `count` includes open and unfinished feedings; minutes and ml only count what is recorded. |
| `sleep` | `{totalMinutes, napMinutes, nightMinutes, count, longestMinutes, open?: {startedAt, elapsedMinutes}}` |
| `awakeMinutes` | window minutes − sleep minutes in the window |
| `diapers` | `{count, byType:{wet,dirty,mixed,dry}, lastAt?}` |
| `entries[]` | `{kind, id, startedAt, endedAt?, summary, loggedBy?, unfinished?}`, chronological |
| `incomplete` | true when a fetch was truncated |

**Sleep rules:**
- minutes are split across days by overlap;
- `count` and `longest` go to the day the sleep started;
- an open sleep adds elapsed minutes up to now, **capped at 16 h**, and sets `open`;
- a stale sleep adds nothing.

**Midnight.** The client re-requests `/api/days` when its local date in the child's timezone changes while the screen is visible.

### 5.5 Conflicts, retries and concurrency

**`409 STATE_CONFLICT`:**
- the client refetches `/api/state` at once;
- it shows the toast "Состояние изменилось на другом устройстве";
- it closes the sheet only if the entity it targeted is now gone or closed; otherwise it keeps the sheet and its values.

**Finishing an already-finished entity** (another parent was faster): the conflict toast plus a refetch. No error dialog.

**Timeout or 502 on a write:**
- the client refetches `/api/state`, and the Day screen if it is loaded, before re-enabling the button;
- the toast says "Не удалось проверить, сохранилось ли — проверьте список";
- there is no automatic retry.

**Double taps:** an action button is disabled from tap until its request settles.

**Child binding:** each sheet and request is bound to the child selected when the sheet was opened.
- The sheet header shows the child's name when there are several children.
- Switching child closes open sheets (after confirmation if values were entered).
- Responses for a child other than the current one are discarded.

**Expired session:** a `401` while a sheet is open keeps the sheet's values in memory, shows a re-login overlay, and after login re-validates the user. If the same user logs back in, the sheet stays open for resubmission. If a different user logs in, the sheet is discarded.

### 5.6 Medical card screen (P5)

Read-only. `GET /api/medcard` calls these in parallel; each failure is reported in `errors[section]`:
- `medical.profile` (json, all sections);
- `medical.planned_actions` (`includeResolved: false`);
- `medical.list_vital_signs` (weight and height, `limit: 100`).

Sections:
1. Витальные показатели: the latest values, plus weight and height growth charts (line + dots over time, values normalized to kg/cm for plotting; owner decision 2026-12-13) with the raw history tables kept but collapsed underneath ("Записи (N)").
2. Предстоящее: planned actions by due date, overdue first and highlighted.
3. Прививки: done, newest first.
4. Анализы: the latest results.
5. Рекомендации: nutrition guidance and non-vaccination planned actions.
6. Аллергии, Диагнозы, Лекарства: shown only when non-empty.

### 5.7 Refresh and loading (C6, C7)

**Triggers:**
- a screen is opened;
- `visibilitychange` → visible (debounced 1 s, and skipped on `/login`);
- the refresh button;
- after each successful write (state, plus Day if it is in the store);
- the midnight rollover (§5.4);
- **live signals on `/ws/state`** (rev 4): a `changed` signal for the current child refetches state, plus Day when it is in the store, plus Med card when the kind is `vital_signs` and it is in the store; a `resync` signal (or any WS (re)connect) refetches every cached screen. Bursts are coalesced (~300 ms); hidden tabs skip the refetch (the visibility trigger covers them). This is what makes a voice-logged feeding appear without pressing refresh.

**Request handling:**
- concurrent identical requests are coalesced;
- a superseded request is aborted (`AbortController`);
- a refresh never resets an open sheet.

No background polling. The live channel is push, not polling; when it is down the manual triggers above remain the fallback (the WS reconnects with capped backoff, 2→30 s, and probes `/api/session` on close like Miranda's driver).

**Loading:**
- a global thin progress bar while any request is in flight;
- skeletons only when the store has no data for that child and screen;
- otherwise the previous data stays visible, dimmed.

### 5.8 Logging (C8)

- **Output:** `slog` text handler to stdout and to `logs/miranda-baby-terminal.log` (lumberjack). Level, dir, size and backups come from config.
- **Every inbound request:** `method`, `path`, `user`, `child?`, `status`, `duration_ms`, `request_id`.
- **Every MCP call:** `tool`, `user`, `subject`, `request_id`, `duration_ms`, `error_code?` at Info. The full arguments and structured result at Debug.
- **Every `miranda-auth` call:** endpoint, `user?`, result code, duration.
- **Client log:** `/api/client-log` events are logged at Info with `source=client`. The PWA batches them and flushes on `visibilitychange` → hidden.
- **Never logged:** passwords, cookies, session tokens, bearer tokens and WebAuthn bodies. They are wrapped in a redacting type at decode.

### 5.9 Undo (D3)

When `baby-terminal-undo` is on, every successful write shows a toast for 10 s, e.g. "Подгузник записан · Отменить" (the toast draws its own check icon; the text carries none). Tapping "Отменить" reverts the action:

| Action | Revert |
|---|---|
| Diaper log, instant feeding, feeding start, sleep start, walk start | `DELETE /api/entries/{kind}/{id}` for the entry just created |
| Feeding finish, sleep finish | Delete the closed entry, then re-create it open with its original start fields (`log_feeding` without `endedAt` and amounts / `log_sleep` without `endedAt`). The entry gets a new id, and `loggedBy` becomes the current user. If the re-create fails (e.g. another sleep was opened meanwhile), the closed entry is re-logged as it was and the UI shows an error. |
| Walk finish (rev 7) | Delete the closed walk, then re-create it at its original start and finish it at its original end (`log_walk` with `startedAt`, then `finish_walk` with `endedAt`). The entry gets a new id; if the re-create fails the state refetch shows the truth. |

**Rules:**
- Only the latest action can be undone; a new action replaces the toast.
- Undo is bound to the child and the user who performed the action.
- The toast disappears on child switch or logout.
- Undo calls go through the normal routes, so they are logged and conflict-handled (§5.5).
- When undo is off, a plain confirmation toast without a button is shown instead.

### 5.10 No LLM (C9)

- No `miranda-llm` or LLM SDK in the module graph.
- Only the §3.4 tools are called (enforced in the terminal and in the card).

### 5.11 Push notifications (rev 5)

A Web Push notification tells the family when someone **starts or finishes a feeding, sleep or walk (walk: rev 7), or logs a diaper change**, whatever wrote the entry — the PWA, Miranda by voice, or the card itself. It rides the same card `journal_changed` signal as `/ws/state`, so no write path is special.

- **Classification.** The signal says only `created`/`updated`/`deleted`. For `created`/`updated` the BFF reads the child's state as the signal's `loggedBy` user and decides: a feeding/sleep/walk whose id is the open entry and was `created` → *started*; one that is no longer open → *finished* (a back-filled or instant entry counts as finished); an `updated` entry that is still open is an edit and is not announced; diaper `created` → *diaper changed*; diaper `updated` and every `deleted` are not announced.
- **Who gets it.** Every registered device whose user can read that child (the §5.1 access probe, evaluated per signal and failing closed) **except the device that made the write**: write routes note `X-Device-Id` for ≤15 s per (child, journal, user), and the notifier skips that device. Another device of the same user is still notified. Writes with no device id (Miranda by voice) notify everyone.
- **Text.** Localised on the server per subscription language (`push_*` keys, en/be/ru): title is the child's display name, body e.g. "Feeding started", "Woke up", "Walk started", "Diaper changed". The tag `<child>:<kind>` collapses a start and its finish into one tray entry.
- **Enrolment.** Settings → Notifications toggle (per device). Turning it on asks the browser permission, subscribes with the VAPID public key from `GET /api/push/config` and registers via `PUT /api/push/subscription`; turning it off or logging out deletes the registration. The page re-registers an enabled device on every open and on a language change. iPhone needs the PWA installed to the Home Screen.
- **Subscription hygiene.** An endpoint must be `https` on a DNS name (no IP literal, no localhost). A push service answering 404/410 deletes the row. A user can remove only their own rows.
- **Failure.** A failed send is logged and dropped — no retry; a missed push is recovered by the app's normal refetch on open.
- **Config.** `push.enabled` (default `false`), `push.db_path` (`data/push.db`), `push.vapid_public_key_env` / `push.vapid_private_key_env`, `push.subject` (required when enabled). `miranda-baby-terminal -gen-vapid` prints a key pair as `.env` lines.

### 5.12 Photo album (rev 6)

A fourth tab, "Baby album" (`#/album`), shows the child's photos as square thumbnails, 4 per row, newest first, where the first tile is the "Add photo" button (dashed square, plus sign, label) that uploads from the phone gallery; photos on their way show as preview tiles with a spinner. Tapping a thumbnail opens the photo full screen with a close (✕) button.

- **API.** `GET /api/photos` → `{photos:[{id,contentType,size,thumbSize,width,height,createdAt}]}`; `POST /api/photos` (multipart, field `photo`) → `201` with the record, `413 TOO_LARGE`, `415 UNSUPPORTED_TYPE`, `422 BAD_IMAGE`; `GET /api/photos/{id}/thumb` and `/image` → the bytes. All take `?child=` and need a session.
- **No direct file access.** Bytes are readable only through these routes (session cookie + the §5.1 access probe); a child the user cannot read, another child's photo and a malformed id are all `404`. Responses carry `Cache-Control: private, max-age=31536000, immutable` and `nosniff`.
- **Processing.** JPEG and PNG only (type sniffed from the bytes), ≤ `album.max_upload_mb` (25), ≤ 40 MP. The backend applies the EXIF orientation, crops the centre square, scales to 360 px and encodes a JPEG thumbnail (PNG alpha flattened on white). The original is stored untouched.
- **Storage.** Bytes sit behind the `album.Blobs` interface (local directory `data/photos/` today; the next iteration swaps in a NAS/Synology implementation without an API change). The `photos` table (`data/album.db`) holds id, child, uploader, content type, original and thumbnail sizes, width/height, created-at; a listed photo always has both files (files first, row last, rollback on failure).
- **Access.** Upload needs read access to the child (the card has no photo permission); the uploader is recorded but not shown.
- **Config.** `album.enabled` (default `true`), `album.dir`, `album.db_path`, `album.max_upload_mb`. The reverse proxy must allow bodies of that size (`client_max_body_size`).
- **Paging.** In the full-screen viewer a horizontal swipe (or ←/→) moves to the neighbouring photo in grid order with a slide animation, rubber-banding at the first and last; a counter shows "n / total".
- **Delete.** `DELETE /api/photos/{id}` → `204`, `404` as above; the full-screen viewer has a trash button with a confirmation dialog. Same rule as upload: anyone who can see the child. The row is removed first, then both files.
- **iPhone Live Photos.** From a web form iOS gives only the still frame (a JPEG; Safari converts HEIC for `image/*` inputs), so a Live Photo is stored as an ordinary photo — the motion part is not stored. A raw HEIC/HEIF that still reaches the page is re-encoded to JPEG in the browser before upload.
- **Not in rev 6:** edit, captions, albums, video.

## 6. Entry Points & User Flows

- **Path A, first open or no session:** `/login`.
  - The biometric button is primary and the password form secondary.
  - The last method used is remembered in `baby-terminal-last-login-method`.
  - Success → Main for the selected child.
- **Path B, installed PWA with a valid session:** Main → `/api/state` → the buttons reflect the open feeding and sleep.
- **Path C, resume from background:** the current screen refreshes (§5.7).
- **Path D, tab bar:** Главный `#/`, День малыша `#/day`, Медкарта `#/card` (hash router as in Miranda). An unknown hash falls back to `#/`.
- **Path E, started elsewhere:** a feeding or sleep started by voice through Miranda or on another phone shows up as open after the next fetch and can be finished here.
- **Path F, Settings:** the gear icon in the header → `#/settings` (§7.8). Settings is not a tab: the bottom bar keeps the PRD's three items.
- **Logout:** Settings → "Выйти". This clears the in-memory store; device preferences (theme, language, child, undo) are kept.

## 7. UI States & Layout

### 7.1 Shell

- **Layout:**
  - viewport meta with `viewport-fit=cover`;
  - a header with `pt-[env(safe-area-inset-top)]`: the child's name and age (tappable with several children), the refresh button, the theme toggle and the settings gear;
  - content;
  - a fixed bottom tab bar, 64 px plus `env(safe-area-inset-bottom)`, with three tabs (icon plus label) (P3);
  - the content gets bottom padding equal to the bar height plus the inset.
- **New code:** Miranda has no bottom bar, so this is new. It reuses the router's `[data-nav-link]` active-state toggling.
- **Layering:** sheets and dialogs mount outside the router container, so a tab switch doesn't unmount them; they sit above the tab bar with their own safe-area padding. Toasts sit above the tab bar. The browser Back button closes an open sheet before it navigates.
- **Screen lifecycle:** each screen's `unmount` clears its timers and listeners.

### 7.2 Main screen

- Four full-width buttons, each at least 96 px high: Feeding, Diaper, Sleep, Walk. Each shows a secondary line, e.g. "последнее: 14:20 (2 ч 05 мин назад)".
- An open feeding, sleep or walk turns its button into the active state: "Окончить кормление (левая)" / "Проснулся" / "Закончить прогулку", a large timer and its event color (`--color-feed` / `--color-sleep` / `--color-walk`).
- Several can be active at once. The layout fits the buttons, the header and the tab bar without horizontal scrolling.
- `extraOpenFeedings > 0` shows a small "+n незавершённых" link to the Day list.

### 7.3 Day screen

A date picker above the blocks (§5.4): a native date input (max = the child's today) selects the newer day of the pair; a "Сегодня" button appears while a custom date is selected and resets to the default. With a custom date the block headers show the localized dates instead of "Сегодня"/"Вчера".

Two visually separate blocks, "Сегодня" (top) and "Вчера" (below, with a muted header) by default (P4). Each block has:
- summary cards for Еда, Сон, Прогулка and Подгузники;
- a 24-hour strip chart: bars for processes in the main lane (sleep and timed feedings never overlap; walks use `--color-walk`, an emerald contrasting amber feed and violet sleep, and where a walk overlaps a sleep or feeding that segment is striped diagonally in the two events' colors, so the legend needs no mixed-color entries), dots for facts (instant feedings and diapers), and a now-line today;
- an entry list. Tapping an entry opens a detail sheet with "Удалить" and, for an unfinished feeding, "Указать окончание". There are no swipe or long-press gestures.

### 7.4 Med card screen

Collapsible sections from §5.6. Empty sections show "Пока нет данных".

### 7.5 State precedence (per screen, highest wins)

1. no access to any child (a full screen);
2. offline: `navigator.onLine === false` or an `offline` event shows the "Нет связи" banner, and write buttons are disabled;
3. `502 UPSTREAM_UNAVAILABLE` / `AUTH_UNAVAILABLE` shows the banner "Медкарта недоступна" with "Повторить", and the last data is kept;
4. read-only for this child: the "Только просмотр" chip, with writes disabled;
5. loading (a skeleton on the first load, otherwise the progress bar);
6. `incomplete` shows a warning chip;
7. populated or empty (a friendly illustration).

The offline banner and the 502 banner are never shown together. Offline wins.

### 7.6 Theme (C4, C5)

- **Mechanism:** Miranda's two-state toggle mechanism:
  - the `.dark` class on `<html>`;
  - the inline pre-paint script in both shells, which defaults to dark until the first toggle (owner decision 2026-12-17; the OS preference is ignored);
  - the `fouc-lock`.
  The storage key is `baby-terminal-theme`.
- **Tokens:** Miranda's semantic tokens, plus `--color-feed`, `--color-sleep`, `--color-walk` and `--color-diaper` in light and dark variants.
- **Theme colors:** a terminal-specific `theme-color` per theme, kept in sync between `theme.js` and the pre-paint script.
- **Style:** rounder corners, an emoji or illustration per action, playful empty-state copy.
- **Night:** in dark theme, large surfaces use the darkest palette.

### 7.7 PWA

- **Manifest:**
  - `name` "Малыш", `short_name` "Малыш", with its own icons, distinct from Miranda's;
  - `start_url` "/", `scope` "/";
  - `orientation` `portrait-primary`.
- **Service worker:** network-only for fetches (it caches nothing). Rev 5 adds the `push` and `notificationclick` handlers (§5.11); they are the only non-fetch behaviour.

### 7.8 Settings screen

Route `#/settings`, opened by the gear icon in the header. It is not one of the three tabs; the bottom bar stays visible, with no tab active. Rows, top to bottom:

1. **Малыш:** only with several visible children. A radio list of names and ages; the selected one is checked.
2. **Язык / Мова / Language:** English, Беларуская, Русский (each in its own language).
3. **Отмена последнего действия:** a switch, default on, with a one-line explanation.
4. **Тема:** Светлая / Тёмная, the same state as the header toggle.
5. **Аккаунт:** the logged-in user's name and "Выйти".

**Localization.**
- All UI strings live in `static/i18n/{en,be,ru}.json`, following Miranda's `internal/webui/i18n/locales` structure, and are used by both the Go templates and the JS.
- Enum labels (feeding types, diaper types, stool colors, places) are translated.
- Medical-card content (diagnosis names, recommendations, lab names) is shown exactly as stored, untranslated.

## 8. Component Behavior

| Component | Trigger | Behavior / defaults |
|---|---|---|
| Feeding type picker | "Начать кормление" | Bottom sheet; last-used type highlighted. Breast → side row (Левая / Правая / Обе); bottle/formula → optional offered ml and formula name + "Начать"; water/solids → instant form |
| Finish feeding sheet | "Окончить кормление" | Prefilled (§5.2); "Сохранить" disabled until valid; "Удалить кормление" with confirmation |
| Diaper sheet | "Поменять подгузник" | Four big buttons; stool chips only for dirty/mixed |
| Sleep finish sheet | "Проснулся" (night sleep) or stale sleep | `wakeups` stepper (night); a required time for stale sleep; "Удалить этот сон" for stale sleep |
| Time picker | "Изменить время" | `datetime-local`, default now, at most +1 h |
| Entry detail sheet | Tap an entry in the Day list | Details plus "Удалить" (with confirmation); "Указать окончание" for an unfinished feeding |
| Child list (Settings) | Settings, or a tap on the child's name in the header | Lists the visible children as radio items; choosing one closes open sheets (§5.5), returns to the previous screen and loads that child's store or a fresh fetch |
| Language selector (Settings) | Settings | English / Беларуская / Русский; applies at once with no reload of data (strings are swapped client-side and the cookie is updated for the shells) |
| Undo toggle (Settings) | Settings | "Отмена последнего действия" on/off, default on |
| Undo toast | After a successful log, start or finish | §5.9; above the tab bar; one toast at a time (a new action replaces it, and the previous action can no longer be undone) |
| Refresh button | Tap | Spins while loading; disabled during the request |
| Confirmation dialogs | Delete, discard sheet | In-app dialog, never `window.confirm` |

## 9. Settings & Configuration

**User-facing** (per device; §7.8):
- theme: the two-state toggle, as in Miranda, also reachable from the header;
- language: en, be or ru;
- child: only with several visible children;
- undo toast: on or off.

**Deployment config** (`config/config.yaml.dist`, skeleton conventions):

| Key | Default |
|---|---|
| `http_addr` | `127.0.0.1:8796` (behind Nginx) |
| `tls.enabled` | `true` (prod behind the reverse proxy: `false`, as Miranda does) |
| `tls.cert_dir` | `data/tls` |
| `public_origin` | required, https (prod: `https://baby.<MIRANDA_HOST>`) |
| `auth.url` | `https://127.0.0.1:8795` |
| `auth.token_env` | `MIRANDA_AUTH_CLIENT_TOKEN_BABY_TERMINAL` |
| `auth.ca_cert` | none |
| `auth.introspect_cache_ttl` | `60s` |
| `medical_card.url` | `https://127.0.0.1:8791/mcp` |
| `medical_card.token_env` | `MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL` |
| `medical_card.ca_cert` | none |
| `medical_card.timeout` | `10s` |
| `children[]` | required, non-empty: `{id, display_name, birth_date, timezone}` |
| `logging.level` | `info` |
| `logging.dir` | `logs` |
| `logging.max_size_mb` | none |
| `logging.max_backups` | none |
| `push.enabled` | `false` |
| `push.db_path` | `data/push.db` |
| `push.vapid_public_key_env` / `push.vapid_private_key_env` | `BABY_TERMINAL_VAPID_PUBLIC_KEY` / `BABY_TERMINAL_VAPID_PRIVATE_KEY` |
| `push.subject` | required when `push.enabled` (`mailto:` or https) |

`validate()` rejects:
- an empty `children`;
- an empty or duplicate child `id`;
- an invalid `timezone` or `birth_date`;
- a `public_origin` that is not https;
- with `push.enabled`: an empty `db_path` or VAPID env name, or a `subject` that is neither `mailto:` nor https.

Startup is fatal if either token env var is empty, or if `push.enabled` and either VAPID env var is empty.

### 9.1 Build & deploy (same as the sibling services)

**Repo layout** (from `miranda-service-skeleton`):
- module `github.com/archer-developer/miranda-baby-terminal`, binary `cmd/miranda-baby-terminal`;
- `config/config.yaml.dist` is tracked; `config/*.yaml` and `.env` are gitignored;
- `.env.example`, `data/.gitkeep`, `logs/.gitkeep`;
- `.golangci.yml` with the skeleton's linter set.

**Makefile:**
- targets `build`, `run`, `fmt`, `lint`, `test` (`-race`), `check` (fmt + lint + test), `tools`, `deploy`;
- plus `css`: Tailwind v4 standalone CLI downloaded by `make tools` into `bin/`, as in Miranda's `scripts/build-css.sh` and `download-tailwindcli.sh`;
- `build` and `deploy` run `css` first, so the embedded `styles.css` is always fresh.

**`scripts/deploy.sh`** is the skeleton's script, filled in:
- Inputs: `MIRANDA_DEPLOY_HOST` is required, never hardcoded. `remote_dir`, `service_name` and `binary_name` are `miranda-baby-terminal`.
- Build: CSS, then cross-compile `GOOS=linux GOARCH=amd64 CGO_ENABLED=0` to `dist/miranda-baby-terminal-linux-amd64`.
- Unit: write the `systemd --user` unit (`WorkingDirectory=%h/miranda-baby-terminal`, `Restart=on-failure`).
- Install: `scp` the binary as `.new`, then an atomic `mv`; then `daemon-reload`, `enable --now`, `restart`.
- Checks: the linger check and warning, then a post-restart health check `curl -fsS http://127.0.0.1:8796/healthz` (plain HTTP on loopback behind Nginx; with `tls.enabled: true` it uses `https` and `-k`, as `miranda-medical-card/scripts/deploy.sh` does) with 5 retries; the script exits non-zero on failure.
- Never touches `config/*.yaml`, `.env`, `data/` or `logs/` on the host.
- No `setcap` is needed: the terminal binds an unprivileged loopback port, and Nginx owns 443.

**Documentation:** `README.md` documents first-deploy steps:
- copy `config.yaml.dist` → `config/config.yaml`;
- create `.env` with both tokens;
- register client `baby-terminal` in `miranda-auth` and the terminal token in the medical card's `auth.tokens[]`;
- the deploy-time identity and timezone checks from §5.1.

Also `CLAUDE.md` in the family shape, including "What's deliberately not here".

### 9.2 Address, TLS and reverse proxy (D2)

Real host details (host, domains, proxy paths, certificate names) are kept out of this repository on purpose. Below, `<MIRANDA_HOST>` is Miranda's public host name, which is also its WebAuthn `rp_id`.

**Address.** The terminal is served at `https://baby.<MIRANDA_HOST>`.
- It is a subdomain of the `rp_id`, so existing passkeys work unchanged.
- It resolves to the same address as Miranda.

**Reverse proxy.** The host already runs an Nginx reverse proxy that terminates TLS and proxies Miranda over plain HTTP on loopback. The terminal follows the same pattern:
- in production: `http_addr: 127.0.0.1:8796`, `tls.enabled: false`;
- Nginx proxies `https://baby.<MIRANDA_HOST>` → `http://127.0.0.1:8796`;
- session cookies still carry `Secure`, because the browser only ever sees https.

**Template.** The repo tracks only a template, `deploy/nginx/baby.conf.example`, with placeholders:

```nginx
server {
    listen 443 ssl;
    listen [::]:443 ssl;
    server_name baby.<MIRANDA_HOST>;

    ssl_certificate     <CERT_DIR>/fullchain.pem;
    ssl_certificate_key <CERT_DIR>/privkey.pem;
    ssl_protocols       TLSv1.2 TLSv1.3;

    location / {
        proxy_pass http://127.0.0.1:8796;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

**Steps** (manual; `deploy.sh` doesn't touch the proxy or certificates). The README describes them generically:
1. Let the proxy's port-80 server answer ACME challenges for `baby.<MIRANDA_HOST>`.
2. Add `baby.<MIRANDA_HOST>` to the existing certificate (or issue a new one). Passkeys and PWA install need a trusted certificate; a self-signed one is not enough.
3. Install the filled-in template in the proxy's config directory, validate (`nginx -t`), and reload.

**Isolation from Miranda.**
- Both apps use host-only cookies (no `Domain` attribute), so Miranda's session cookie is never sent to the terminal and vice versa. A test asserts the terminal never sets `Domain`.
- Storage, the service worker and the manifest are per-origin and therefore separate.

**Logs.** The client IP is taken from `X-Real-IP` only when the request comes from loopback.

## 10. Open Questions

- None blocking. The host setup was verified on 2026-12-10; the details are deliberately not recorded in this repo.

## 11. Out of Scope

- **Side tracking:** in-feeding side switching and segment tracking (the side split is entered at finish).
- **Editing:** editing finished entries (only delete and re-log); `edit_last_sleep` is not exposed.
- **More journals:** logging vitals, symptoms or documents, and fetal movements.
- **Offline:** offline queueing and an offline app shell.
- **Reminders:** scheduled or time-based reminders ("time to feed"). Event notifications are in scope (§5.11).
- **Account management:** passkey or password management (stays in Miranda's Profile screen).
- **Several children at once:** a combined multi-child view (one selected child at a time).
- **Charts:** anything beyond the 24-hour strip and the weight/height growth charts.
- **Who finished:** a "finished by" attribution on feedings (the card has `loggedBy` only for the creator).

## 12. Acceptance Checklist

### API
- [ ] S-1 [API] `POST /api/auth/password` relays to `miranda-auth` as client `baby-terminal` and sets the `baby_terminal_session` cookie (host-only, HttpOnly, Secure, SameSite=Lax) (P1)
- [ ] S-2 [API] `POST /api/auth/webauthn/begin` and `/finish` relay to `miranda-auth` discoverable login: begin with no body, finish with `{challenge_id, credential}` unchanged; the PWA's `navigator.credentials.get()` call never requests the PRF extension (P1)
- [ ] S-3 [API] Data routes reject an unconfigured `child` (`400 UNKNOWN_CHILD`); `child` defaults to the only child when one is configured and is required (`400 CHILD_REQUIRED`) when several are (P1)
- [ ] S-4 [API] Every `/api/*` route except the login routes returns `401` without a session that is valid per introspection; an unreachable `miranda-auth` returns `502 AUTH_UNAVAILABLE` and keeps the cookie (P1)
- [ ] S-5 [API] Introspection results are cached ≤60 s, and logout evicts the entry and calls `/v1/logout` (P1)
- [ ] S-6 [API] `GET /api/state` returns `serverTime`, `openFeeding`, `extraOpenFeedings`, `openSleep`, `staleSleep`, `lastFeeding`, `lastDiaper`, following the §4.4 definitions (P2)
- [ ] S-7 [API] Card `USER_NOT_FOUND` → `403 NO_ACCESS`; card `INVALID_*` on a state route → `409 STATE_CONFLICT` with `details.cause`, and on other routes → 422; card down or timing out → `502 UPSTREAM_UNAVAILABLE` (C2)
- [ ] S-8 [API] `GET /api/days` returns `{today, yesterday}` `DayStats` with the §5.4 fields (P4)
- [ ] S-9 [API] `GET /api/medcard` returns profile, planned actions and vital signs, with per-section `errors` (P5)
- [ ] S-10 [API] `DELETE /api/entries/{kind}/{id}` calls the matching `medical.delete_*` (C2)
- [ ] S-11 [API] `POST /api/client-log` accepts ≤50 events (400 otherwise) and returns 204 (C8)
- [ ] S-12 [API] `/healthz`, `/sw.js`, `/static/**` and the manifest are served without auth; `/healthz` returns no version or config (C1)
- [ ] S-13 [API] `/api/session` omits children for which the access probe returns `USER_NOT_FOUND`, and caches probe results for 10 min (P1)
- [ ] S-72 [API] Password login maps `miranda-auth` `INVALID_CREDENTIALS` → `401 INVALID_CREDENTIALS` and `RATE_LIMITED` → `429 RATE_LIMITED` with the upstream `Retry-After` header (P1)
- [ ] S-73 [API] Passkey login maps `INVALID_ASSERTION` and `INVALID_CEREMONY` → `401 PASSKEY_FAILED`, and `ORIGIN_NOT_ALLOWED`/`BAD_CREDENTIAL` → `400 PASSKEY_FAILED` (P1)

### Data
- [ ] S-14 [DATA] The terminal persists no baby data: the only database is the push-subscription file (no journal content), the browser stores only the §4.1 preference keys and the `baby_terminal_lang` cookie, and the service worker caches nothing (C3, rev 5)
- [ ] S-15 [DATA] (medical card) `medical.finish_feeding` sets `endedAt` and merged fields on a feeding with no `endedAt`, through `UPDATE … AND ended_at IS NULL`; a second concurrent finish gets `INVALID_FEEDING` (P2, C3)
- [ ] S-16 [DATA] (medical card) `finish_feeding` without `feedingId` targets the most recent feeding with no end time that started within 4 h; with none → `INVALID_FEEDING` (P2)
- [ ] S-17 [DATA] (medical card) `finish_feeding` validates the merged row with `log_feeding`'s rules (4 h, 1..120 min, fields per type, `eatenMl` ≤ `offeredMl`); it rejects `water` and `solids`; for a single breast side it defaults the minutes to the elapsed time; for `both` it requires minutes (P2, C2)
- [ ] S-18 [DATA] (medical card) `finish_feeding` honors `writable_with`; another user's or an unknown `feedingId` behaves exactly like not-found (`Test*_UserIsolation`) (P1)
- [ ] S-19 [DATA] (medical card) `auth.tokens[].allowed_tools` restricts `tools/call` (`FORBIDDEN_TOOL`) and `tools/list`; the legacy `auth_token_env` still works with all tools (C9)
- [ ] S-20 [DATA] (medical card) Docs updated: `15-feeding.md` §4, `11-journals.md`, the `01-overview.md` tool list; the `finish_feeding` description steers Miranda's model to it for "закончила кормить" (C2)

### Logic
- [ ] S-21 [LOGIC] `userId` is always the session username and `subjectId` is always a configured child; the browser cannot set either beyond choosing a configured child (P1, C2)
- [ ] S-22 [LOGIC] The MCP client refuses any tool outside §3.4 before a network call, tested against every LLM tool name (C9)
- [ ] S-23 [LOGIC] The module graph contains no `miranda-llm` or LLM SDK (a `go list -deps` test) (C9)
- [ ] S-24 [LOGIC] Breast start sends `log_feeding` with `type`, `breastSide` and no `endedAt` or minutes; bottle/formula start may include `offeredMl` and `formulaName` (P2, C2)
- [ ] S-25 [LOGIC] Open feeding = no `endedAt`, no `leftMinutes`/`rightMinutes`/`eatenMl`, type breast/expressed_milk/formula, start within 4 h; a voice-logged bottle with `eatenMl` is never open (P2)
- [ ] S-26 [LOGIC] A feeding started through Miranda (voice) is shown as open and finished by the terminal, covered by a test with a fake card (P2)
- [ ] S-27 [LOGIC] Water and solids log instantly via `log_feeding` with no timer (P2, C2)
- [ ] S-28 [LOGIC] "Заснул" → `log_sleep` without `endedAt`; "Проснулся" → `finish_sleep` (P2)
- [ ] S-29 [LOGIC] An open sleep over 16 h is reported as `staleSleep`, never one-tap finished, and adds nothing to totals (P2, P4)
- [ ] S-30 [LOGIC] Diaper `wet`/`dry` carry no stool fields; `dirty`/`mixed` accept only the card's enums (C2)
- [ ] S-31 [LOGIC] Day windows use the child's `timezone`, and today ends at `now` (P4)
- [ ] S-32 [LOGIC] A sleep from 22:00 yesterday to 06:00 today gives 120 min yesterday and 360 min today, with `count` on yesterday (P4)
- [ ] S-33 [LOGIC] An open sleep adds its elapsed minutes, capped at 16 h, to today and sets `sleep.open` (P4)
- [ ] S-34 [LOGIC] `list_sleeps` is fetched from `yesterday-1` (P4)
- [ ] S-35 [LOGIC] `truncated` sets `incomplete=true` (P4)
- [ ] S-36 [LOGIC] `awakeMinutes` = window minutes − sleep minutes in the window (P4)
- [ ] S-37 [LOGIC] Every request and MCP call is logged with `request_id`, `user`, `duration_ms`; MCP arguments and results are logged at Debug (C8)
- [ ] S-38 [LOGIC] Secrets (password, cookie, session token, bearer tokens, WebAuthn bodies) never appear in logs (a captured-log test) (C8)
- [ ] S-39 [LOGIC] Startup fails on an empty token env var or a failed `validate()`
- [ ] S-40 [LOGIC] Card and auth TLS use the pinned `ca_cert`; no `InsecureSkipVerify`
- [ ] S-62 [LOGIC] `scripts/deploy.sh` requires `MIRANDA_DEPLOY_HOST`, builds CSS and a static `linux/amd64` binary, installs a `systemd --user` unit, swaps the binary atomically, warns when linger is off, and exits non-zero if `/healthz` fails after 5 tries
- [ ] S-63 [LOGIC] `scripts/deploy.sh` never writes `config/*.yaml`, `.env`, `data/` or `logs/` on the host
- [ ] S-64 [LOGIC] `make check` (fmt + lint + `test -race`) passes; the Makefile has `css` and `tools` targets that download the Tailwind standalone CLI (no Node)
- [ ] S-71 [LOGIC] `deploy/nginx/baby.conf.example` (placeholders only: no real host, paths or IPs) proxies 443 to `http://127.0.0.1:8796`; the README documents the certificate and reload steps generically; `public_origin` comes from the gitignored config; the terminal's cookies have no `Domain` attribute (a test checks this) (P1)
- [ ] S-65 [LOGIC] `README.md` documents the first deploy (config, `.env`, client registration in `miranda-auth` and the medical card, identity and timezone checks); `CLAUDE.md` follows the family shape

### UI
- [ ] S-41 [UI] The bottom tab bar has Главный, День малыша, Медкарта with the active state, respects the safe-area inset, and content is never hidden under it (P3)
- [ ] S-42 [UI] The main screen shows four large buttons (Feeding, Diaper, Sleep, Walk); open feeding, open sleep and open walk each show an active button with a live timer, and they fit together on a 360×640 viewport (P2, rev 7)
- [ ] S-43 [UI] Timers are correct after a reload and on a second device (state comes from the server, with clock skew corrected by `serverTime`) (P2, C3)
- [ ] S-44 [UI] The type picker offers Грудь (Левая / Правая / Обе), Сцеженное молоко, Смесь, Вода, Прикорм (C2)
- [ ] S-45 [UI] The finish sheet prefills breast minutes from elapsed time (split in half for Обе), requires `eatenMl` for bottle/formula, blocks invalid values, and forces an end time when elapsed exceeds 4 h (P2, C2)
- [ ] S-46 [UI] The stale-sleep sheet requires a wake-up time within 16 h, or offers deletion (P2)
- [ ] S-47 [UI] `409 STATE_CONFLICT` refetches state and shows "Состояние изменилось на другом устройстве" (P2)
- [ ] S-48 [UI] A timeout or 502 on a write refetches state before re-enabling the button, with no automatic retry (P2)
- [ ] S-49 [UI] With one visible child, Settings shows no choice; with several, Settings lists them, the choice persists in `baby-terminal-child`, switching closes sheets and discards responses for the previous child, and the header name opens Settings (P2, P4, P5)
- [ ] S-50 [UI] The first `403 NO_ACCESS` on a write puts the child into read-only mode (writes disabled, "Только просмотр"); having no visible children shows the no-access screen with logout (P1)
- [ ] S-51 [UI] The Day screen shows "Сегодня" and "Вчера" as separate blocks with summary cards (Еда, Сон, Прогулка, Подгузники), a 24-hour strip and an entry list; an entry tap opens a detail sheet with delete and "Указать окончание" (P4, rev 7)
- [ ] S-52 [UI] The Med card screen shows the §5.6 sections, with overdue items highlighted and "Пока нет данных" when a section is empty (P5)
- [ ] S-53 [UI] Refetch on screen open, `visibilitychange` (debounced, not on `/login`), the refresh button, after writes and at midnight; identical requests are coalesced and superseded ones aborted; open sheets are never reset (C6)
- [ ] S-54 [UI] A global progress bar shows while any request is in flight; the pressed button is disabled with a spinner; data already in the store stays visible, dimmed, instead of a skeleton (C7)
- [ ] S-55 [UI] Screen states follow the §7.5 precedence; the offline and 502 banners are never shown together (C6, C7)
- [ ] S-56 [UI] A 401 with an open sheet keeps its values, shows a re-login overlay, and keeps the sheet only if the same user logs back in (P1)
- [ ] S-57 [UI] Two-state theme toggle with Miranda's mechanism and the `baby-terminal-theme` key; no flash on load; feed/sleep/diaper accents in both themes (C4, C5)
- [ ] S-58 [UI] The login page offers biometric login (primary) and a password form, and remembers the last method (P1)
- [ ] S-74 [UI] On `429 RATE_LIMITED` the login page shows "too many attempts, try again in N min" (N = `Retry-After` rounded up to minutes), in the selected language (P1)
- [ ] S-59 [UI] Settings has "Выйти"; logout clears the in-memory store and keeps device preferences (P1)
- [ ] S-66 [UI] Settings (`#/settings`, opened from the header gear, not a tab) has language, child (several children only), undo toggle, theme and logout (P3)
- [ ] S-67 [UI] Every UI string exists in `en`, `be` and `ru` locale files (a test fails on missing keys); a language change applies immediately and persists in `baby_terminal_lang`; dates, times and durations use `Intl` for the chosen locale
- [ ] S-68 [UI] The default language is the best `Accept-Language` match among en/be/ru, falling back to `ru`
- [ ] S-69 [UI] With undo on, every successful log, start and finish shows a 10 s "Отменить" toast; tapping it reverts the action as in §5.9 and refreshes state; with undo off, a plain confirmation toast is shown
- [ ] S-70 [LOGIC] Undo of a finish deletes the closed entry and re-creates it open with the same start fields; if the re-create fails, the UI shows an error and the closed entry is restored (P2)
- [ ] S-60 [UI] UI actions (action taps, sheet confirm and cancel, tab and child switches, settings changes, undo, refresh) are sent to `/api/client-log` (C8)
- [ ] S-61 [UI] The frontend is vanilla-JS ES modules with Tailwind v4 built by the standalone CLI, embedded in the Go binary; no Node toolchain; the manifest has its own name and icons, and push code is limited to the §5.11 service-worker handlers and `push.js` (C1, rev 5)
- [ ] S-75 [LOGIC] A journal write by another client (e.g. Miranda by voice) updates the open terminal's home screen without pressing refresh: the card emits the signal, the BFF forwards it over `/ws/state`, the PWA refetches the affected screens (rev 4, card ADR 015) (P1)
- [ ] S-76 [API] `/ws/state` requires a valid session cookie (401 otherwise) and delivers a `changed` signal only for children visible to that session; a card-stream disconnect broadcasts `resync` (rev 4) (P1)
- [ ] S-77 [UI] With the live channel down (card or BFF unreachable), the app degrades to the manual §5.7 triggers: the upstream banner shows and the refresh button still works; the WS reconnects with capped backoff (rev 4) (P1)
- [ ] S-78 [UI] The header shows the live-connection indicator (design-system StatusPill, like Miranda's nav dot): `color-success-dot` when the `/ws/state` socket is live, faint pulsing dot while (re)connecting; label in en/be/ru on wide screens, dot-only with localized `title`/`aria-label` on phones (rev 4) (P2)
- [ ] S-79 [LOGIC] A started/finished feeding, sleep or walk and a logged diaper produce one notification per eligible device, whether the write came from the PWA, Miranda by voice or the card; `updated` edits of an open entry, diaper updates and deletes produce none (rev 5, rev 7, §5.11) (P1)
- [ ] S-80 [LOGIC] The device that made the write (matched by `X-Device-Id` within 15 s) is not notified; the same user's other devices and other parents are; a write without a device id notifies everyone (rev 5)
- [ ] S-81 [API] A device is notified only if its user can read the child at the card; a failed access probe sends nothing (fail closed) (rev 5)
- [ ] S-82 [API] `/api/push/config` and the subscription routes require a session; the subscription's user is the introspected session user, never the body; a user cannot delete another user's registration; endpoints that are not https on a DNS name are rejected with 400 (rev 5)
- [ ] S-83 [DATA] The push database holds only subscription rows (endpoint, keys, username, device id, language); a 404/410 from the push service deletes the row (rev 5)
- [ ] S-84 [UI] Settings → Notifications offers a per-device toggle; it explains an unsupported browser (incl. iPhone outside the Home Screen), a denied permission and a server without push; turning it on prompts for permission only from the tap (rev 5)
- [ ] S-85 [UI] Logging out removes the device's registration and clears `baby-terminal-push`; a different user logging in on the device is not subscribed until they opt in (rev 5)
- [ ] S-86 [UI] The notification text is in the language the device used at registration (en/be/ru) and re-registers on a language change; tapping it focuses or opens the app (rev 5)
- [ ] S-87 [API] With `push.enabled: false` no VAPID key or database is needed, `/api/push/config` answers `{enabled:false}` and the registration routes are not mounted; with it enabled, a missing VAPID env var fails startup (rev 5)
- [ ] S-88 [LOGIC] `loggedBy` from the card signal is used server-side only and never appears in `/ws/state` messages (rev 5)

### Album (rev 6)
- [ ] S-89 [API] `/api/photos` routes require a session and are mounted only when the album is enabled; an unreadable child, another child's photo and a malformed id are `404` (rev 6, §5.12)
- [ ] S-90 [API] `POST /api/photos` accepts JPEG/PNG sniffed from the bytes and rejects other content (`415`), oversize bodies (`413`) and undecodable images (`422`) without storing anything (rev 6)
- [ ] S-91 [LOGIC] The thumbnail is a 360 px centre-cropped square JPEG with the EXIF orientation applied; width/height in the record are the displayed ones (rev 6)
- [ ] S-92 [DATA] Each photo has a `photos` row and both files; originals are stored byte for byte; a failed upload leaves neither (rev 6)
- [ ] S-93 [API] Photo bytes are served only by the controller with private immutable caching and `nosniff`; no static route exposes `data/photos` (rev 6)
- [ ] S-94 [UI] The bottom bar has a fourth tab "Baby album" (en/be/ru); the grid is 4 square tiles per row, newest first, with an empty state (rev 6)
- [ ] S-95 [UI] "Add photo" opens the gallery, shows progress per file, refreshes the grid and toasts failures by cause (too large, unsupported) (rev 6)
- [ ] S-96 [UI] Tapping a thumbnail opens the photo full screen with a ✕ close button (also Esc); leaving the tab or switching child closes it (rev 6)
- [ ] S-97 [API] `DELETE /api/photos/{id}` needs a session, removes the row and both files, and is `404` for an unreadable child, another child's photo or a malformed id; the viewer confirms before deleting and closes afterwards (rev 6)
- [ ] S-98 [UI] In the full-screen viewer, swiping left/right (or ←/→) pages to the next/previous photo with a slide, rubber-bands at the ends and shows "n / total"; deleting a photo there moves to its neighbour and closes the viewer after the last one (rev 6)


### Walk (rev 7)
- [ ] S-99 [API] `GET /api/state` includes `openWalk`, `staleWalk` and `lastWalkEnd`, fetched from `medical.list_walks` with the window `today-2..today`; an open walk older than 16 h is reported as `staleWalk` and never as `openWalk` (rev 7, §4.4, §5.3)
- [ ] S-100 [API] `POST /api/walks/start` logs an open walk (no `endedAt`, optional `startedAt`) and `POST /api/walks/finish` closes the single open walk with no id (optional `endedAt`); both return `{walk}` in the child's timezone, send `X-Device-Id`-based origin hints, and map `INVALID_*` to `409 STATE_CONFLICT` with `details.cause` (rev 7)
- [ ] S-101 [API] `DELETE /api/entries/walk/{id}` calls `medical.delete_walk` with `walkId` and requires a session, like the other entry kinds (rev 7)
- [ ] S-102 [UI] The main screen has a fourth walk button: "Начать прогулку" logs a walk with one tap and no extra fields; while open the button is active with a live timer and reads "Закончить прогулку", which finishes it with one tap and no options (rev 7, §5.3)
- [ ] S-103 [UI] A stale walk, or an "already open" `STATE_CONFLICT` with no open walk in state, opens a sheet requiring a return time within start + 16 h and offering "Удалить эту прогулку"; a stale walk is never offered for one-tap finish (rev 7, §5.3)
- [ ] S-104 [UI] With undo on, undo of a walk start deletes the walk; undo of a walk finish deletes the closed walk and re-creates it with its original start and end; both refresh state and days (rev 7, §5.9)
- [ ] S-105 [UI] The Day screen shows a Walk summary card (count, total minutes, open elapsed), walk bars in the main lane of the 24-hour strip (a process like sleep, open walks running to now / the day's end, `--color-walk` contrasting sleep and feeding, overlaps with a sleep or feeding drawn as diagonal alternating stripes of the two event colors, legend entry included) and walk entries ("Прогулка · 45 мин" / "Прогулка · без окончания") in the chronological list, deletable from the detail sheet; strings exist in en/be/ru (rev 7, §7.3)
- [ ] S-106 [LOGIC] A started/finished walk produces push notifications (`walk_started`/`walk_finished`, localized per subscription languages) and refreshes open screens over `/ws/state`; the card's allowlist for the terminal token includes `medical.log_walk`, `medical.finish_walk`, `medical.list_walks`, `medical.delete_walk` (rev 7, §3.4, §5.11)
