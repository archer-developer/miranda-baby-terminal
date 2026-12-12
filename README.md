# miranda-baby-terminal

A phone-first installable PWA + Go backend for logging a baby's feedings,
diapers and sleep with one tap — at night, without voice — and for seeing
the child's day and medical card. Part of the [Miranda](../miranda) family.

- Product requirements: `docs/prd/index.md`
- Binding spec (65 acceptance items): `docs/specs/2026-12-09-baby-terminal-spec.md`
- Documentation index: `docs/README.md`

**Status: implemented, pre-deploy.** The backend (auth relay, MCP client,
session/child middleware, all §3.2 API routes) and the PWA (login, main
screen with sheets and undo, Day, Medical card, Settings; en/be/ru) are in
place against the spec. Remaining before production: the owner sign-offs
below and the first deploy itself.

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

Host details are deliberately kept out of this repository.

## License

PolyForm Noncommercial 1.0.0, as the rest of the family.