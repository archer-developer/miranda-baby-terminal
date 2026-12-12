# miranda-baby-terminal

A phone-first installable PWA + Go backend for logging a baby's feedings,
diapers and sleep with one tap — at night, without voice — and for seeing
the child's day and medical card. Part of the [Miranda](../miranda) family.

- Product requirements: `docs/prd/index.md`
- Binding spec (65 acceptance items): `docs/specs/2026-12-09-baby-terminal-spec.md`
- Documentation index: `docs/README.md`

**Status: in development.** The backend bootstrap (config, logging,
`/healthz`) is in place; routes, upstream clients and the PWA land
incrementally against the spec.

## How it works

The backend (BFF) holds the only secrets: its `miranda-auth` client token
(verify-only, `key_release: false`) and its **own** medical-card MCP token
with a server-side tool allowlist. The browser never talks to either
upstream directly. All data comes from the medical card; the terminal
stores nothing. No LLM is involved — every screen is deterministic.

## Development

```bash
make tools   # goimports + golangci-lint
make check   # fmt + lint + test -race — the quality gate
make run     # build + run (needs config/config.yaml and .env, see below)
```

Local config: copy `config/config.yaml.dist` to `config/config.yaml`, set
`public_origin` and `children[]`; copy `.env.example` to `.env` and fill
both tokens. `GOPRIVATE=github.com/archer-developer/*` is required for the
family's private modules; local multi-repo dev uses the workspace `go.work`.

## First deploy (outline)

1. Register client `baby-terminal` in miranda-auth (`key_release: false`,
   `allowed_origins: [https://baby.<MIRANDA_HOST>]`) and the terminal token
   in the medical card's `auth.tokens[]` with the spec §3.4 allowlist.
2. Deploy-time identity checks: every parent's auth username must equal a
   medical-card `users[].id`; each configured child's timezone must equal
   the card's `users[].timezone`.
3. On the host: copy `config.yaml.dist` → `config/config.yaml`
   (`http_addr: 127.0.0.1:8796`, `tls.enabled: false`,
   `public_origin: https://baby.<MIRANDA_HOST>`), create `.env` with both
   tokens.
4. Nginx: issue/extend a trusted certificate for `baby.<MIRANDA_HOST>`
   (passkeys and PWA install need a trusted cert, not self-signed), install
   `deploy/nginx/baby.conf.example` filled in, `nginx -t`, reload.
5. `MIRANDA_DEPLOY_HOST=user@host ./scripts/deploy.sh` — builds CSS + a
   static linux/amd64 binary, installs a systemd --user unit, smoke-checks
   `/healthz`. Never touches host-side config/.env/data/logs.

Host details are deliberately kept out of this repository.

## License

PolyForm Noncommercial 1.0.0, as the rest of the family.